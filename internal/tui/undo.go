package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The agent already keeps a byte-for-byte backup of every file it replaces,
// but the backup name alone does not say which file it came from, so /undo had
// nothing to restore. This file records an explicit journal of writes so undo
// and redo are real operations instead of a message pointing at a directory.
//
// Location: <project>/.easycode/journal.json (project scoped, like settings).
// Entries are appended only after a successful write.

type journalEntry struct {
	Time    time.Time `json:"time"`
	Path    string    `json:"path"`    // workspace-relative
	Backup  string    `json:"backup"`  // absolute path, empty when the file was new
	Existed bool      `json:"existed"` // false means undo deletes the file
	// RedoContent is the content the agent wrote. It is captured at undo time
	// so /redo can put it back without asking the model again.
	RedoContent string `json:"redo_content,omitempty"`
	// RedoPresent marks that RedoContent holds a meaningful (possibly empty)
	// value, so an intentionally empty file is not confused with "unknown".
	RedoPresent bool `json:"redo_present,omitempty"`
}

type journal struct {
	// RedoStack holds undo records in the order they were undone so /redo
	// restores the newest first.
	RedoStack []journalEntry `json:"redo_stack,omitempty"`
	Entries   []journalEntry `json:"entries"`
}

func (m *Model) journalPath() string {
	return filepath.Join(m.svc.Root, ".easycode", "journal.json")
}

func (m *Model) loadJournal() journal {
	var j journal
	data, err := os.ReadFile(m.journalPath())
	if err != nil {
		return j
	}
	if err := json.Unmarshal(data, &j); err != nil {
		return journal{} // a corrupt journal must never block undo
	}
	return j
}

func (m *Model) saveJournal(j journal) error {
	path := m.journalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// Keep the journal bounded; old entries are the least useful.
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

// recordWrite appends a successful write to the journal.
func (m *Model) recordWrite(path, backup string, existed bool) {
	j := m.loadJournal()
	j.Entries = append(j.Entries, journalEntry{
		Time:    time.Now().UTC(),
		Path:    path,
		Backup:  backup,
		Existed: existed,
	})
	_ = m.saveJournal(j)
}

// discoverBackups maps backup files produced by the agent to the files they
// belong to. The agent writes "before-write-*.bak" per session; the newest
// backup is assumed to belong to the newest journal entry without one, which
// is how a write that happened before journaling still becomes undoable.
func (m *Model) discoverBackups() []string {
	root := filepath.Join(m.svc.Root, ".easycode", "backups")
	var out []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".bak") {
			out = append(out, p)
		}
		return nil
	})
	sort.SliceStable(out, func(i, k int) bool {
		ai, _ := os.Stat(out[i])
		ak, _ := os.Stat(out[k])
		if ai == nil || ak == nil {
			return false
		}
		return ai.ModTime().After(ak.ModTime())
	})
	return out
}

// undo restores the most recent recorded write.
func (m *Model) undo() (tea.Model, tea.Cmd) {
	if m.running {
		m.appendLine(warnStyle.Render("! 작업 중에는 되돌릴 수 없습니다."))
		return m, nil
	}
	j := m.loadJournal()
	if len(j.Entries) == 0 {
		m.appendLine(dimStyle.Render("되돌릴 변경이 없습니다."))
		if backups := m.discoverBackups(); len(backups) > 0 {
			m.appendLine(dimStyle.Render("  백업은 있으나 기록이 없어 자동 복원할 수 없습니다: ") +
				textStyle.Render(filepath.Dir(backups[0])))
		}
		m.appendLine("")
		return m, nil
	}

	last := j.Entries[len(j.Entries)-1]
	target := filepath.Join(m.svc.Root, last.Path)

	// Capture what the agent wrote so /redo can restore it later.
	if data, err := os.ReadFile(target); err == nil {
		last.RedoContent = string(data)
		last.RedoPresent = true
	}

	if last.Existed {
		if last.Backup == "" {
			m.appendLine(errStyle.Render("백업 경로가 기록되지 않아 복원할 수 없습니다: " + last.Path))
			m.appendLine("")
			return m, nil
		}
		data, err := os.ReadFile(last.Backup)
		if err != nil {
			m.appendLine(errStyle.Render("백업을 읽지 못했습니다: " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		if err := m.writeFileAtomic(target, data); err != nil {
			m.appendLine(errStyle.Render("복원에 실패했습니다: " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		m.appendLine(okStyle.Render("↶ 되돌렸습니다: ") + textStyle.Render(last.Path))
		m.appendLine(dimStyle.Render("  이전 내용을 복원했습니다 (백업: " + filepath.Base(last.Backup) + ")"))
	} else {
		// The file did not exist before the write: undo means remove it.
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			m.appendLine(errStyle.Render("삭제하지 못했습니다: " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		m.appendLine(okStyle.Render("↶ 되돌렸습니다: ") + textStyle.Render(last.Path))
		m.appendLine(dimStyle.Render("  새로 만들어진 파일이라 삭제했습니다."))
	}

	j.Entries = j.Entries[:len(j.Entries)-1]
	j.RedoStack = append(j.RedoStack, last)
	if err := m.saveJournal(j); err != nil {
		m.appendLine(warnStyle.Render("! 변경 일지를 저장하지 못했습니다: " + err.Error()))
	}
	m.appendLine("")
	return m, nil
}

// redo re-applies the most recently undone write.
func (m *Model) redo() (tea.Model, tea.Cmd) {
	if m.running {
		m.appendLine(warnStyle.Render("! 작업 중에는 되돌릴 수 없습니다."))
		return m, nil
	}
	j := m.loadJournal()
	if len(j.RedoStack) == 0 {
		m.appendLine(dimStyle.Render("복구할 변경이 없습니다."))
		m.appendLine("")
		return m, nil
	}

	entry := j.RedoStack[len(j.RedoStack)-1]
	target := filepath.Join(m.svc.Root, entry.Path)

	switch {
	case entry.RedoPresent:
		if err := m.writeFileAtomic(target, []byte(entry.RedoContent)); err != nil {
			m.appendLine(errStyle.Render("복구에 실패했습니다: " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		m.appendLine(okStyle.Render("↷ 복구했습니다: ") + textStyle.Render(entry.Path))
	default:
		m.appendLine(errStyle.Render("복구할 내용이 기록되지 않았습니다: " + entry.Path))
		m.appendLine("")
		return m, nil
	}

	j.RedoStack = j.RedoStack[:len(j.RedoStack)-1]
	j.Entries = append(j.Entries, entry)
	if err := m.saveJournal(j); err != nil {
		m.appendLine(warnStyle.Render("! 변경 일지를 저장하지 못했습니다: " + err.Error()))
	}
	m.appendLine("")
	return m, nil
}

// writeFileAtomic replaces a file's contents without leaving a partial file.
func (m *Model) writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".undo-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// describeChange is used by the transcript to show what a tool changed.
func describeChange(path string, existed bool) string {
	if existed {
		return fmt.Sprintf("수정 %s", path)
	}
	return fmt.Sprintf("생성 %s", path)
}
