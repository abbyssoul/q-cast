package tablet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// piece is how much one upload request carries. The size used by the
	// quaderno tool: 16 MB/s at home, against 12 MB/s with 1 MB.
	piece = 8 << 20
	// pieceTimeout allows 140 kB/s for a piece.
	pieceTimeout = time.Minute
	// stallTimeout ends a download that receives nothing for this long. An
	// unplugged tablet hangs instead of failing.
	stallTimeout = 30 * time.Second
)

// ErrNameTaken means that the folder has a document of that name already. The
// tablet doesn't tell upper and lower case apart here.
var ErrNameTaken = errors.New("the name is taken in that folder")

// ErrNotEmpty means that DiscardUpload found a document with content, and left it.
var ErrNotEmpty = errors.New("the document has content, so it wasn't deleted")

// Entry is a document or folder. Name and Path must stay out of logs and errors.
type Entry struct {
	ID     string
	Name   string
	Path   string // from the top folder, "Document/..."
	Parent string // ID of the folder it is in; empty for the top folder
	Folder bool
	Note   bool // made on the tablet
	// Size is what the list says. It can be out of date: a page written on was
	// listed at 682 bytes and downloaded as 140 kB.
	Size     int64
	Modified string // ISO 8601
}

type entryJSON struct {
	ID       string `json:"entry_id"`
	Name     string `json:"entry_name"`
	Path     string `json:"entry_path"`
	Type     string `json:"entry_type"`
	Parent   string `json:"parent_folder_id"`
	DocType  string `json:"document_type"`
	Size     string `json:"file_size"`
	Revision string `json:"file_revision"`
	Modified string `json:"modified_date"`
}

func (e entryJSON) entry() Entry {
	size, _ := strconv.ParseInt(e.Size, 10, 64)
	return Entry{ID: e.ID, Name: e.Name, Path: e.Path, Parent: e.Parent, Folder: e.Type == "folder",
		Note: e.DocType == "note", Size: size, Modified: e.Modified}
}

// Entries lists all folders and documents, the top folder first. Uploads that
// never completed are left out by the tablet. 256 entries take 0.35 s over Wi-Fi.
func (c *Client) Entries(ctx context.Context) ([]Entry, error) {
	// The list leaves out the top folder itself.
	b, err := c.get(ctx, "/resolve/entry/path/Document")
	if err != nil {
		return nil, err
	}
	var top entryJSON
	if err := json.Unmarshal(b, &top); err != nil || top.ID == "" || top.Type != "folder" {
		return nil, errors.New("the tablet's top folder isn't understood")
	}
	all := []Entry{top.entry()}
	for offset := 0; ; offset += listPage {
		b, err := c.get(ctx, fmt.Sprintf("/documents2?entry_type=all&fields=entry_id,entry_name,entry_path,"+
			"entry_type,parent_folder_id,document_type,file_size,modified_date&limit=%d&offset=%d", listPage, offset))
		if err != nil {
			return nil, err
		}
		var page struct {
			List []entryJSON `json:"entry_list"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, errors.New("the tablet's list of documents isn't understood")
		}
		for _, e := range page.List {
			all = append(all, e.entry())
		}
		if len(page.List) < listPage {
			return all, nil
		}
	}
}

// Download writes a document, handwriting included, to w. It returns the number
// of bytes written, and an error unless all of them arrived.
func (c *Client) Download(ctx context.Context, id string, w io.Writer) (int64, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stalled := errors.New("the tablet stopped sending")
	watch := time.AfterFunc(c.stall, func() { cancel(stalled) })
	defer watch.Stop()
	res, err := c.stream(ctx, http.MethodGet, "/documents/"+url.PathEscape(id)+"/file", nil, "")
	if err != nil {
		return 0, stallCause(ctx, err)
	}
	defer res.Body.Close()
	watch.Reset(c.stall)
	n, err := io.Copy(w, &resetReader{r: res.Body, after: func() { watch.Reset(c.stall) }})
	if err != nil {
		return n, stallCause(ctx, err)
	}
	if res.ContentLength >= 0 && n != res.ContentLength {
		return n, fmt.Errorf("the download was cut short: %d of %d bytes", n, res.ContentLength)
	}
	return n, nil
}

// stallCause prefers the reason the context was ended for.
func stallCause(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return cause
	}
	return err
}

type resetReader struct {
	r     io.Reader
	after func()
}

func (r *resetReader) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	if n > 0 {
		r.after()
	}
	return n, err
}

// CreateDocument makes an empty document in a folder and returns its ID. Until
// Upload completes, the tablet leaves it out of every list, so the caller must
// keep the ID to remove it if the upload doesn't complete.
func (c *Client) CreateDocument(ctx context.Context, folder, name string) (string, error) {
	b, err := c.call(ctx, http.MethodPost, "/documents", map[string]string{
		"parent_folder_id": folder, "file_name": name, "document_source": "",
	})
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusBadRequest && se.Code == "40007" {
		return "", ErrNameTaken
	}
	if err != nil {
		return "", err
	}
	var v struct {
		ID string `json:"document_id"`
	}
	if err := json.Unmarshal(b, &v); err != nil || v.ID == "" {
		return "", errors.New("the tablet's answer to a new document isn't understood")
	}
	return v.ID, nil
}

// Upload sends the content of a document made by CreateDocument, in pieces.
// progress, if not nil, learns how many bytes the tablet has.
func (c *Client) Upload(ctx context.Context, id string, r io.ReaderAt, size int64, progress func(int64)) error {
	if size <= 0 {
		return errors.New("an empty file can't be uploaded")
	}
	buf := make([]byte, min(size, piece))
	for offset := int64(0); ; {
		n, err := r.ReadAt(buf[:min(size-offset, piece)], offset)
		if err != nil && !(errors.Is(err, io.EOF) && int64(n) == size-offset) {
			return err
		}
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		// The name here is ignored: the document has one already. A fixed one keeps
		// the user's out of a header the tablet has to parse.
		fw, err := mw.CreateFormFile("file", "altair.pdf")
		if err != nil {
			return err
		}
		_, _ = fw.Write(buf[:n])
		if err := mw.Close(); err != nil {
			return err
		}
		pctx, cancel := context.WithTimeout(ctx, pieceTimeout)
		path := fmt.Sprintf("/documents/%s/file?offset_bytes=%d&total_bytes=%d", url.PathEscape(id), offset, size)
		res, err := c.stream(pctx, http.MethodPut, path, body.Bytes(), mw.FormDataContentType())
		var answer []byte
		if err == nil {
			answer, err = io.ReadAll(io.LimitReader(res.Body, 4096))
			res.Body.Close()
		}
		cancel()
		if err != nil {
			return err
		}
		var v struct {
			Completed string `json:"completed"`
			Current   string `json:"current_bytes"`
		}
		if err := json.Unmarshal(answer, &v); err != nil {
			return errors.New("the tablet's answer to an upload isn't understood")
		}
		got, err := strconv.ParseInt(v.Current, 10, 64)
		switch {
		case err != nil || got > size:
			return errors.New("the tablet's answer to an upload isn't understood")
		case got >= size && v.Completed == "yes":
			if progress != nil {
				progress(size)
			}
			return nil
		case got >= size:
			return errors.New("the tablet received everything but didn't accept the document")
		case got <= offset:
			return errors.New("the upload doesn't move on")
		}
		offset = got
		if progress != nil {
			progress(got)
		}
	}
}

// DiscardUpload deletes a document made by CreateDocument whose upload didn't
// complete. It deletes nothing that has content: then it returns ErrNotEmpty. A
// document that is gone already is no error.
func (c *Client) DiscardUpload(ctx context.Context, id string) error {
	b, err := c.get(ctx, "/documents2/"+url.PathEscape(id))
	if NotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var e entryJSON
	if err := json.Unmarshal(b, &e); err != nil || e.ID != id {
		return errors.New("the tablet's answer about a document isn't understood")
	}
	if e.Type == "folder" || e.Size != "0" {
		return ErrNotEmpty
	}
	var body any
	if e.Revision != "" {
		// Refused if the document changes in between.
		body = map[string]string{"target_revision": e.Revision}
	}
	_, err = c.call(ctx, http.MethodDelete, "/documents/"+url.PathEscape(id), body)
	if NotFound(err) {
		return nil
	}
	return err
}
