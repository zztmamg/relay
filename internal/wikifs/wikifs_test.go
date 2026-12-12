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

func TestWikiRecordsOnlyVisibleUnstagedMarkdown(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	write := func(name, value string) {
		t.Helper()
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(value), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		out, err := git(ctx, root, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	write("notes.txt", "not part of this wiki")
	write(".cache/notes.md", "hidden")
	write("docs/.draft.md", "hidden")
	write("docs/决定 [1].md", "# 决定")
	write("other/README.md", "nested")
	if _, err := git(ctx, filepath.Join(root, "other"), "init", "-q"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes.txt", filepath.Join(root, "link.md")); err != nil {
		t.Fatal(err)
	}
	call(t, Call{Operation: "init", Root: root})
	if got := run("ls-files"); got != "docs/决定 [1].md\nindex.md\n" {
		t.Fatal("unexpected tracked files", got)
	}
	for _, name := range []string{"link.md", "other/README.md"} {
		if _, err := Execute(ctx, Call{Operation: "read", Root: root, Path: name}); err == nil {
			t.Fatal("read excluded page", name)
		}
	}

	write("staged.md", "for a separate commit")
	run("add", "--", "notes.txt", "staged.md")
	write("staged.md", "further work")
	write("later.md", "external edit")
	write("index.md", "updated index")
	if err := os.Remove(filepath.Join(root, "docs", "决定 [1].md")); err != nil {
		t.Fatal(err)
	}
	if got := call(t, Call{Operation: "preview", Root: root}).Pages; len(got) != 3 {
		t.Fatal("unexpected preview", got)
	}
	if got := run("log", "--format=%s"); got != "建立 Wiki\n" {
		t.Fatal("preview wrote history", got)
	}

	note := call(t, Call{Operation: "note", Root: root, Path: "chat-2", Body: "private note", Message: "save", Author: "Member"})
	if got := run("log", "-1", "--format=", "--name-only"); strings.TrimSpace(got) != note.Path {
		t.Fatal("note included other changes", got)
	}
	call(t, Call{Operation: "tree", Root: root})
	if got := run("log", "-1", "--format=", "--name-only", "--no-renames"); got != "docs/决定 [1].md\nindex.md\nlater.md\n" {
		t.Fatal("unexpected auto-commit", got)
	}
	if changes := call(t, Call{Operation: "history", Root: root}).Changes; len(changes) != 3 {
		t.Fatal("opening history changed it", changes)
	}
	if got := run("diff", "--cached", "--name-only"); got != "notes.txt\nstaged.md\n" {
		t.Fatal("staged changes not preserved", got)
	}
	if got := run("show", ":staged.md"); got != "for a separate commit" {
		t.Fatal("staged contents changed", got)
	}
}

func TestWikiNoteRefusesSymlinkedInbox(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	call(t, Call{Operation: "init", Root: root})
	if err := os.Symlink(outside, filepath.Join(root, inboxDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := Execute(t.Context(), Call{Operation: "note", Root: root, Path: "chat", Body: "note", Message: "save"}); err == nil {
		t.Fatal("accepted linked inbox")
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatal("wrote outside Wiki", entries, err)
	}
}

func TestWikiSearchChineseQuestionsAndBestPassage(t *testing.T) {
	root := t.TempDir()
	call(t, Call{Operation: "init", Root: root})
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.md", "# 项目介绍\n任务助手可在项目中工作。\n这里说明测试工具。")
	write("b.md", "# 工具\n任务助手的方案获批后可维护项目资料。")
	write("c.md", "# 约定\n\n"+strings.Repeat("示例", 200)+"方案批准前只能读，测试须等待批准。")
	write("d.md", "# 流程\n请查阅部署办法。")
	write("e.md", "# 部署办法\n在候选环境操作。")
	write("f.md", "# 其他\n部署后请查看处理办法。")
	write("g.md", "# 运行环境\n设置 BUILD_TARGET 指定产物。")
	find := func(query string, limit int) []Hit {
		return call(t, Call{Root: root, Operation: "search", Query: query, Limit: limit}).Hits
	}
	for _, query := range []string{"任务助手的方案批准之前，它可以跑测试吗？", "批准前 测试"} {
		hits := find(query, 0)
		if len(hits) == 0 || hits[0].Path != "c.md" || hits[0].Line != 3 || !strings.Contains(hits[0].Snippet, "测试须等待批准") || !strings.HasPrefix(hits[0].Snippet, "…") {
			t.Fatalf("no relevant passage for %s: %+v", query, hits)
		}
	}
	if hits := find("部署办法", 1); len(hits) != 1 || hits[0].Path != "e.md" || hits[0].Line != 1 {
		t.Fatal("heading should outrank a body match", hits)
	}
	if hits := find("怎么设置 build_target？", 0); len(hits) != 1 || hits[0].Path != "g.md" || hits[0].Line != 2 {
		t.Fatal("mixed identifier", hits)
	}
	if hits := find("UNDEFINED_TARGET", 0); len(hits) != 0 {
		t.Fatal("unexpected partial identifier matches", hits)
	}
	if hits := find("d.md", 1); len(hits) != 1 || hits[0].Path != "d.md" || hits[0].Line != 0 {
		t.Fatal("file name", hits)
	}
}
