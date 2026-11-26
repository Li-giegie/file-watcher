package file_watcher

import (
	"context"
	"log"
	"os"
	"testing"
)

func TestWatcher(t *testing.T) {
	root := os.Getenv("FILE_WATCHER_ROOT")
	err := NewWatcher(root, func(id int, kind EventKind, info FileInfo) error {
		log.Println(id, kind.String(), info.String())
		return nil
	}).Serve(context.Background())
	if err != nil {
		t.Fatal(err)
	}
}
