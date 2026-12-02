package command

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/freeKrpark/ncp-object-storage-terminal/client"
)

func TestChangeDirectory(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "docs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(base, "file.pdf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		target  string
		want    string
		wantErr bool
	}{
		{"relative dir", "docs", filepath.Join(base, "docs"), false},
		{"parent", "docs/..", base, false},
		{"absolute dir", filepath.Join(base, "docs"), filepath.Join(base, "docs"), false},
		{"missing", "nope", "", true},
		{"file is not a dir", "file.pdf", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := changeDirectory(base, tt.target)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSetWorkersAndBreakPoint(t *testing.T) {
	cmd := &Command{Client: &client.ObjectClient{NumWorkers: 1}}

	tests := []struct {
		input   string
		handler func(string) (string, bool)
		ok      bool
	}{
		{"workers 8", cmd.HandleSetWorkers, true},
		{"workers 0", cmd.HandleSetWorkers, false},
		{"workers abc", cmd.HandleSetWorkers, false},
		{"breakpoint 120", cmd.HandleSetBreakPoint, true},
		{"breakpoint -1", cmd.HandleSetBreakPoint, false},
	}
	for _, tt := range tests {
		msg, _ := tt.handler(tt.input)
		if ok := !strings.HasPrefix(msg, "Failed"); ok != tt.ok {
			t.Errorf("%q: got %q, want ok=%v", tt.input, msg, tt.ok)
		}
	}
	if cmd.Client.NumWorkers != 8 || cmd.Client.BreakPoint != 120 {
		t.Errorf("workers=%d breakpoint=%d, want 8 and 120", cmd.Client.NumWorkers, cmd.Client.BreakPoint)
	}
}
