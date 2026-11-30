package store

import (
	"context"
	"testing"
)

func TestFoldersItemsAndCounts(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, err := s.CreateUser(ctx, "alice", "password123", "", true)
	if err != nil {
		t.Fatal(err)
	}
	parent, err := s.FindOrCreateFolderPath(ctx, u.ID, "Tech/Go")
	if err != nil || parent == nil {
		t.Fatal(err)
	}
	root, _ := s.FindOrCreateFolderPath(ctx, u.ID, "Tech")
	// moving a folder into its own child must fail
	if err := s.UpdateFolder(ctx, u.ID, *root, FolderPatch{ParentID: &parent}); err == nil {
		t.Error("expected cycle error")
	}
	f, err := s.CreateFeed(ctx, &Feed{UserID: u.ID, FolderID: parent, Kind: "rss", URL: "https://example.com/feed", IncludeInDigest: true})
	if err != nil {
		t.Fatal(err)
	}
	for i, title := range []string{"Gophers unite", "Rust news", "Go generics deep dive"} {
		if _, ok, err := s.InsertItem(ctx, &Item{FeedID: f.ID, UserID: u.ID, GUID: title, Title: title, PublishedAt: int64(1000 + i)}, false); err != nil || !ok {
			t.Fatal(err)
		}
	}
	if _, ok, _ := s.InsertItem(ctx, &Item{FeedID: f.ID, UserID: u.ID, GUID: "Rust news", Title: "dup", PublishedAt: 1}, false); ok {
		t.Error("duplicate GUID inserted")
	}
	// folder query includes items of feeds in nested folders
	items, err := s.ListItems(ctx, Query{UserID: u.ID, FolderID: *root})
	if err != nil || len(items) != 3 {
		t.Fatalf("folder items = %d, %v", len(items), err)
	}
	found, _ := s.ListItems(ctx, Query{UserID: u.ID, Search: "gener"})
	if len(found) != 1 || found[0].Title != "Go generics deep dive" {
		t.Fatalf("search = %+v", found)
	}
	s.SetStarred(ctx, u.ID, items[0].ID, true)
	s.SetLater(ctx, u.ID, items[1].ID, true)
	if n, _ := s.MarkAllRead(ctx, Query{UserID: u.ID, FeedID: f.ID}, 0); n != 3 {
		t.Errorf("marked %d", n)
	}
	c := s.Counts(ctx, u.ID)
	if c.All != 3 || c.Unread != 0 || c.Starred != 1 || c.Later != 1 {
		t.Errorf("counts = %+v", c)
	}
}

func TestArchive(t *testing.T) {
	ctx := context.Background()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, _ := s.CreateUser(ctx, "bob", "password123", "", true)
	f, _ := s.CreateFeed(ctx, &Feed{UserID: u.ID, Kind: "rss", URL: "https://example.com/feed"})
	var ids []int64
	for i, title := range []string{"alpha", "beta", "gamma"} {
		id, _, err := s.InsertItem(ctx, &Item{FeedID: f.ID, UserID: u.ID, GUID: title, Title: title, PublishedAt: int64(1000 + i)}, false)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	count := func(q Query) int {
		q.UserID = u.ID
		items, err := s.ListItems(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	s.SetLater(ctx, u.ID, ids[0], true)
	if err := s.SetArchived(ctx, u.ID, []int64{ids[0]}, true); err != nil {
		t.Fatal(err)
	}
	it, _ := s.GetItem(ctx, u.ID, ids[0])
	if !it.Archived || !it.Read || it.Later {
		t.Errorf("archived item flags = %+v", it)
	}
	if n := count(Query{FeedID: f.ID}); n != 2 {
		t.Errorf("feed shows %d items, want 2 (archived hidden)", n)
	}
	if n := count(Query{View: "archive"}); n != 1 {
		t.Errorf("archive shows %d", n)
	}
	if n := count(Query{Search: "alpha"}); n != 1 {
		t.Errorf("search should still find archived items, got %d", n)
	}
	// saving for later brings it back out of the archive
	s.SetLater(ctx, u.ID, ids[0], true)
	if it, _ := s.GetItem(ctx, u.ID, ids[0]); it.Archived || !it.Later {
		t.Errorf("later should unarchive: %+v", it)
	}
	// archive the read ones only
	s.SetRead(ctx, u.ID, []int64{ids[1]}, true)
	n, err := s.ArchiveAll(ctx, Query{UserID: u.ID, FeedID: f.ID}, true, 0)
	if err != nil || n != 2 { // ids[0] (read when archived earlier) and ids[1]
		t.Errorf("archive read = %d, %v", n, err)
	}
	c := s.Counts(ctx, u.ID)
	if c.Archived != 2 || c.Unread != 1 {
		t.Errorf("counts = %+v", c)
	}
	// undo restores the exact flags
	if err := s.RestoreFlags(ctx, u.ID, ids[1], ItemFlags{Read: false}); err != nil {
		t.Fatal(err)
	}
	if it, _ := s.GetItem(ctx, u.ID, ids[1]); it.Archived || it.Read {
		t.Errorf("restore = %+v", it)
	}
}
