package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Settings are the user's choices.
type Settings struct {
	AutoConnect bool `json:"auto_connect"` // connect as soon as the tablet is plugged in
	Notify      bool `json:"notify"`       // say so when the tablet is plugged in
	// TabletMenu puts "Start casting" in the menu of each document on the tablet.
	// It changes the documents' attributes, so it is off until the user turns it on.
	TabletMenu bool   `json:"tablet_menu"`
	SendFolder string `json:"send_folder,omitempty"` // ID of the tablet folder files were last sent to
	SaveFolder string `json:"save_folder,omitempty"` // folder on this computer where a document was last saved
}

// DefaultSettings apply until the user changes something.
var DefaultSettings = Settings{AutoConnect: true, Notify: true}

// SettingsPath is the settings file of this user.
func SettingsPath() (string, error) {
	base, err := os.UserConfigDir()
	return filepath.Join(base, "q-cast", "settings.json"), err
}

// LoadSettings returns the defaults for anything the file doesn't say. The
// settings are usable even if there is an error.
func LoadSettings(path string) (Settings, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultSettings, nil
	}
	if err != nil {
		return DefaultSettings, err
	}
	s := DefaultSettings
	if err := json.Unmarshal(b, &s); err != nil {
		return DefaultSettings, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// SaveSettings replaces the file in one step, so a crash can't leave half of it.
func SaveSettings(path string, s Settings) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
