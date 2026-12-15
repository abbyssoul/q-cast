package tablet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// listPage is how many documents one request lists. The tablet's notes advise 100.
const listPage = 100

// Document is a document on the tablet, without its name: callers here have no use
// for it, and names must stay out of logs.
type Document struct {
	ID      string `json:"entry_id"`
	Reading string `json:"reading_date"` // when it was last read, ISO 8601; may be empty
}

// Attribute is a document's menu entries, which the tablet calls actions. Writing
// it replaces all of them, so entries that others added must be written back as
// they were. They are kept as plain maps for that reason.
type Attribute struct {
	Entries    []map[string]any `json:"action_entry"`
	Performers []map[string]any `json:"action_performer"`
}

// NotFound reports whether err says that the document doesn't exist (any more).
func NotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

// Documents lists all documents, notes included.
func (c *Client) Documents(ctx context.Context) ([]Document, error) {
	var all []Document
	for offset := 0; ; offset += listPage {
		b, err := c.get(ctx, fmt.Sprintf("/documents2?entry_type=documents&fields=entry_id,reading_date&limit=%d&offset=%d",
			listPage, offset))
		if err != nil {
			return nil, err
		}
		var page struct {
			List []Document `json:"entry_list"`
		}
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, errors.New("the tablet's list of documents isn't understood")
		}
		all = append(all, page.List...)
		if len(page.List) < listPage {
			return all, nil
		}
	}
}

// Attribute reads a document's menu entries.
func (c *Client) Attribute(ctx context.Context, id string) (Attribute, error) {
	b, err := c.get(ctx, "/documents/"+url.PathEscape(id)+"/attribute")
	if err != nil {
		return Attribute{}, err
	}
	var a Attribute
	if err := json.Unmarshal(b, &a); err != nil {
		return Attribute{}, errors.New("the tablet's document attribute isn't understood")
	}
	return a, nil
}

// SetAttribute replaces a document's menu entries. It doesn't change the
// document's revision.
func (c *Client) SetAttribute(ctx context.Context, id string, a Attribute) error {
	if a.Entries == nil {
		a.Entries = []map[string]any{}
	}
	if a.Performers == nil {
		a.Performers = []map[string]any{}
	}
	_, err := c.call(ctx, http.MethodPut, "/documents/"+url.PathEscape(id)+"/attribute", a)
	return err
}

// Viewing returns the ID of the open document, or "" if none is open.
func (c *Client) Viewing(ctx context.Context) (string, error) {
	b, err := c.get(ctx, "/viewer/status/current_viewing")
	if err != nil {
		return "", err
	}
	var v struct {
		Views []struct {
			ID string `json:"entry_id"`
		} `json:"views"`
	}
	if err := json.Unmarshal(b, &v); err != nil {
		return "", errors.New("the tablet's viewer status isn't understood")
	}
	if len(v.Views) == 0 {
		return "", nil
	}
	return v.Views[0].ID, nil
}
