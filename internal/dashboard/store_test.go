package dashboard

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnreadableFileDoesNotBlockQuit(t *testing.T) {
	store := NewStore(t.TempDir())
	if err := store.WriteCommand(Command{Action: ActionQuit}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.CommandDir(), "0000.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	commands, err := store.consumeCommands(func(name string) ([]byte, error) {
		if name == path {
			return nil, os.ErrPermission
		}
		return os.ReadFile(name)
	})
	if !errors.Is(err, os.ErrPermission) || len(commands) != 1 || commands[0].Action != ActionQuit {
		t.Fatalf("quit after blocked command: %d, %v", len(commands), err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
