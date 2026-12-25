package tui

import (
	"bufio"
	"bytes"
	"strings"
	"testing"

	"happy-agent/internal/i18n"
)

type trashMockSession struct {
	*fakeSession
	items    []TrashSessionInfo
	restored []string
	purged   []string
	emptied  int
}

func (m *trashMockSession) TrashSessions() []TrashSessionInfo { return m.items }
func (m *trashMockSession) RestoreTrash(prefixes []string) ([]string, error) {
	m.restored = append(m.restored, prefixes...)
	return prefixes, nil
}
func (m *trashMockSession) PurgeTrash(prefixes []string) ([]string, error) {
	m.purged = append(m.purged, prefixes...)
	return prefixes, nil
}
func (m *trashMockSession) EmptyTrash() (int, error) {
	n := len(m.items)
	m.emptied = n
	m.items = nil
	return n, nil
}

func TestREPLTrashCommand(t *testing.T) {
	prev := string(i18n.Current())
	i18n.SetLang("zh")
	defer i18n.SetLang(prev)

	ms := &trashMockSession{
		fakeSession: &fakeSession{},
		items: []TrashSessionInfo{
			{ID: "20261225-100000-abcd", Title: "旧任务", Turns: 4, RemainingDays: 29},
		},
	}
	var out bytes.Buffer
	r := New(ms, "")
	r.interactive = false
	r.out = bufio.NewWriter(&out)
	r.in = bufio.NewReader(strings.NewReader(""))

	_ = r.handleCommand("/trash")
	if !strings.Contains(out.String(), "20261225-100000-abcd") || !strings.Contains(out.String(), "29") {
		t.Fatalf("expected trash item & remaining days in output, got:\n%s", out.String())
	}

	out.Reset()
	_ = r.handleCommand("/trash restore 20261225")
	if len(ms.restored) != 1 || ms.restored[0] != "20261225" {
		t.Fatalf("expected RestoreTrash called with prefix, got %v", ms.restored)
	}

	out.Reset()
	_ = r.handleCommand("/trash purge 20261225")
	if len(ms.purged) != 1 || ms.purged[0] != "20261225" {
		t.Fatalf("expected PurgeTrash called with prefix, got %v", ms.purged)
	}

	out.Reset()
	_ = r.handleCommand("/trash empty")
	if ms.emptied != 1 {
		t.Fatalf("expected EmptyTrash count 1, got %d", ms.emptied)
	}
}
