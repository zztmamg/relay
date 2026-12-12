package wikifs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func call(t *testing.T, c Call) Result {
	t.Helper()
	r, err := Execute(context.Background(), c)
	if err != nil {
		t.Fatalf("%s: %v", c.Operation, err)
	}
	return r
}

func TestWikiIsAGitDirectoryPeopleAndAgentsEdit(t *testing.T) {
	root := filepath.Join(t.TempDir(), "wiki")
	if _, err := Execute(context.Background(), Call{Operation: "tree", Root: root}); err == nil {
		t.Fatal("a directory that was never enabled must not be served")
	}
	call(t, Call{Operation: "init", Root: root})
	call(t, Call{Operation: "init", Root: root}) // enabling twice changes nothing
	if pages := call(t, Call{Operation: "tree", Root: root}).Pages; len(pages) != 1 || pages[0].Path != "index.md" {
		t.Fatal(pages)
	}
	if log := call(t, Call{Operation: "history", Root: root}).Changes; len(log) != 1 {
		t.Fatal("enabling twice must not add history", log)
	}

	// Someone edits in Obsidian: the change enters history when the Wiki is opened.
	if err := os.MkdirAll(filepath.Join(root, "决策"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "决策", "部署.md"), []byte("# 部署\n\n生产发布须先批准候选版本。\n数据库迁移单独批准。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if pages := call(t, Call{Operation: "tree", Root: root}).Pages; len(pages) != 2 {
		t.Fatal(pages)
	}
	log := call(t, Call{Operation: "history", Root: root}).Changes
	if len(log) != 2 || log[0].Subject != "未提交的修改" || len(log[0].Files) != 1 || log[0].Files[0] != "决策/部署.md" {
		t.Fatalf("outside edit was not recorded: %+v", log)
	}

	// Full text, not a preview.
	if body := call(t, Call{Operation: "read", Root: root, Path: "决策/部署.md"}).Body; !strings.Contains(body, "数据库迁移单独批准") {
		t.Fatal(body)
	}
	// Chinese substring search; the page with more of the words comes first.
	hits := call(t, Call{Operation: "search", Root: root, Query: "迁移 批准"}).Hits
	if len(hits) != 1 || hits[0].Path != "决策/部署.md" || hits[0].Matches != 2 || !strings.Contains(hits[0].Snippet, "迁移") {
		t.Fatalf("%+v", hits)
	}
	if hits := call(t, Call{Operation: "search", Root: root, Query: "不存在的词"}).Hits; len(hits) != 0 {
		t.Fatal(hits)
	}

	// A note from a private chat is a new inbox file with its author.
	note := call(t, Call{Operation: "note", Root: root, Path: "Chat-1-42", Body: "客户要求周五前上线。", Message: "保存自私人会话", Author: "Alice"})
	if !strings.HasPrefix(note.Path, "inbox/") || !strings.HasSuffix(note.Path, "-chat-1-42.md") {
		t.Fatal(note.Path)
	}
	if again := call(t, Call{Operation: "note", Root: root, Path: "Chat-1-42", Body: "客户要求周五前上线。", Message: "保存自私人会话", Author: "Alice"}); again.Path != note.Path {
		t.Fatal("saving the same note twice created another file")
	}
	log = call(t, Call{Operation: "history", Root: root, Path: note.Path}).Changes
	if len(log) != 1 || log[0].Author != "Alice" || log[0].Subject != "保存自私人会话" {
		t.Fatalf("%+v", log)
	}
	if patch := call(t, Call{Operation: "show", Root: root, Commit: log[0].Commit}).Body; !strings.Contains(patch, "+客户要求周五前上线。") {
		t.Fatal(patch)
	}

	// Undo: the note disappears, and the undo itself is in history.
	call(t, Call{Operation: "revert", Root: root, Commit: log[0].Commit, Author: "Owner"})
	if _, err := Execute(context.Background(), Call{Operation: "read", Root: root, Path: note.Path}); err != ErrNotFound {
		t.Fatal("reverted note is still there", err)
	}
	if all := call(t, Call{Operation: "history", Root: root}).Changes; all[0].Author != "Owner" || !strings.Contains(all[0].Subject, "Revert") {
		t.Fatalf("%+v", all[0])
	}
}

func TestWikiRefusesPathsOutsideItself(t *testing.T) {
	root := filepath.Join(t.TempDir(), "wiki")
	call(t, Call{Operation: "init", Root: root})
	secret := filepath.Join(filepath.Dir(root), "secret.md")
	if err := os.WriteFile(secret, []byte("token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../secret.md", "/etc/passwd.md", ".git/config.md", "notes.txt", "link.md", "a/../../secret.md"} {
		if r, err := Execute(context.Background(), Call{Operation: "read", Root: root, Path: p}); err == nil {
			t.Fatalf("%q was readable: %q", p, r.Body)
		}
	}
	for _, c := range []string{"HEAD", "--help", "abc", "main; rm -rf /"} {
		if _, err := Execute(context.Background(), Call{Operation: "show", Root: root, Commit: c}); err == nil {
			t.Fatalf("commit %q was accepted", c)
		}
	}
	if _, err := Execute(context.Background(), Call{Operation: "init", Root: "relative/wiki"}); err == nil {
		t.Fatal("a relative root was accepted")
	}
}

func TestWikiRefusesADirectoryInsideAnotherRepository(t *testing.T) {
	ctx, outer := context.Background(), t.TempDir()
	if _, err := git(ctx, outer, "init", "-q"); err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(outer, "docs", "wiki")
	if _, err := Execute(ctx, Call{Operation: "init", Root: inner}); err == nil || !strings.Contains(err.Error(), "另一个 git 仓库") {
		t.Fatal("nested Wiki accepted", err)
	}
	if _, err := os.Stat(filepath.Join(inner, ".git")); err == nil {
		t.Fatal("a repository was created inside another one")
	}
}

func TestEditorStateStaysOutOfHistory(t *testing.T) {
	ctx, root := context.Background(), filepath.Join(t.TempDir(), "wiki")
	if _, err := Execute(ctx, Call{Operation: "init", Root: root}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".obsidian"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".obsidian", "workspace.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := Execute(ctx, Call{Operation: "history", Root: root})
	if err != nil || len(result.Changes) != 1 {
		t.Fatal("editor state produced a change", err, result.Changes)
	}
}
