package sessions

import (
	"testing"
)

func TestSessionTitlePersistsAndPromptTitleIsLocal(t *testing.T) {
	store := NewStore(t.TempDir())
	meta, err := store.Create(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if title := PromptTitle("  Fix   line   numbers in the renderer  "); title != "Fix line numbers in the renderer" {
		t.Fatalf("prompt title=%q", title)
	}
	if err = store.SetTitle(meta.ID, "  Better title "); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load(meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Metadata.Title != "Better title" {
		t.Fatalf("persisted title=%q", loaded.Metadata.Title)
	}
	listed, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if listed[0].Title != "Better title" {
		t.Fatalf("listed title=%q", listed[0].Title)
	}
}
