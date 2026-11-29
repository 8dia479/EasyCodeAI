package daemon

// The write journal, read and written without a TUI Model.
//
// The format is the TUI's (see internal/tui/undo.go): an entries stack plus a
// redo stack, in <project>/.easycode/journal.json. Both surfaces read the same
// file, so an undo in the browser and an undo in the terminal agree.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type journalEntry struct {
	Time        time.Time `json:"time"`
	Path        string    `json:"path"`
	Backup      string    `json:"backup"`
	Existed     bool      `json:"existed"`
	RedoContent string    `json:"redo_content,omitempty"`
	RedoPresent bool      `json:"redo_present,omitempty"`
}

type journal struct {
	RedoStack []journalEntry `json:"redo_stack,omitempty"`
	Entries   []journalEntry `json:"entries"`
	Root      string         `json:"-"`
}

func openJournal(root string) (*journal, error) {
	j := &journal{Root: root}
	data, err := os.ReadFile(j.path())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return j, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, j); err != nil {
		// A corrupt journal must not block undo; start empty.
		return &journal{Root: root}, nil
	}
	return j, nil
}

func (j *journal) path() string {
	return filepath.Join(j.Root, ".easycode", "journal.json")
}

func (j *journal) save() error {
	path := j.path()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if len(j.Entries) > 200 {
		j.Entries = j.Entries[len(j.Entries)-200:]
	}
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (j *journal) pending() []journalEntry { return j.Entries }

// undo restores the newest entry: put the backup back, or delete a file that did
// not exist before the write.
func (j *journal) undo() (string, error) {
	if len(j.Entries) == 0 {
		return "", errors.New("되돌릴 변경이 없습니다")
	}
	e := j.Entries[len(j.Entries)-1]
	full := filepath.Join(j.Root, e.Path)

	if e.Existed {
		data, err := os.ReadFile(e.Backup)
		if err != nil {
			return "", fmt.Errorf("백업을 읽지 못했습니다: %w", err)
		}
		// Remember what is there now, so redo can put it back without the model.
		if cur, err := os.ReadFile(full); err == nil {
			e.RedoContent = string(cur)
			e.RedoPresent = true
		}
		if err := writeAtomic(full, data); err != nil {
			return "", err
		}
	} else {
		if cur, err := os.ReadFile(full); err == nil {
			e.RedoContent = string(cur)
			e.RedoPresent = true
		}
		if err := os.Remove(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}

	j.Entries = j.Entries[:len(j.Entries)-1]
	j.RedoStack = append(j.RedoStack, e)
	return e.Path, j.save()
}

func (j *journal) redo() (string, error) {
	if len(j.RedoStack) == 0 {
		return "", errors.New("복구할 변경이 없습니다")
	}
	e := j.RedoStack[len(j.RedoStack)-1]
	full := filepath.Join(j.Root, e.Path)

	if e.Existed {
		// The backup is still on disk, so redoing means restoring it again.
		if _, err := os.Stat(e.Backup); err == nil {
			j.RedoStack = j.RedoStack[:len(j.RedoStack)-1]
			j.Entries = append(j.Entries, e)
			path, err := j.undo()
			if err != nil {
				return "", err
			}
			return path, nil
		}
	}
	if e.RedoPresent {
		if err := writeAtomic(full, []byte(e.RedoContent)); err != nil {
			return "", err
		}
		if !e.Existed {
			j.RedoStack = j.RedoStack[:len(j.RedoStack)-1]
			j.Entries = append(j.Entries, e)
			return e.Path, j.save()
		}
	}
	return "", errors.New("이 변경은 복구할 수 없습니다")
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
