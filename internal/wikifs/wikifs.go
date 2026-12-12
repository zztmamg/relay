// Package wikifs serves a project Wiki that is a plain git repository of
// Markdown files on an execution node.
//
// The directory is the authority. People edit it with Obsidian or any editor,
// agents edit it with their ordinary file tools, and git keeps the history:
// who changed what, the difference, and the way back. Relay stores nothing
// about the content elsewhere, so there is nothing to keep in step.
package wikifs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

const Protocol = 1

const (
	maxFile   = 2 << 20 // one page shown or written
	maxPatch  = 400 << 10
	maxPages  = 5000
	indexPage = "index.md"
	// Notes saved from private chats wait here until the next tidy-up.
	inboxDir = "inbox"
)

type Call struct {
	Operation string `json:"operation"`
	Root      string `json:"root"`
	Path      string `json:"path,omitempty"`
	Query     string `json:"query,omitempty"`
	Commit    string `json:"commit,omitempty"`
	Body      string `json:"body,omitempty"`
	Message   string `json:"message,omitempty"`
	Author    string `json:"author,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

type Page struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

type Hit struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Snippet string `json:"snippet"`
	Matches int    `json:"matches"` // how many of the query's words this page contains
}

type Change struct {
	Commit  string    `json:"commit"`
	Author  string    `json:"author"`
	At      time.Time `json:"at"`
	Subject string    `json:"subject"`
	Files   []string  `json:"files,omitempty"`
}

type Result struct {
	Protocol  int      `json:"protocol"`
	Pages     []Page   `json:"pages,omitempty"`
	Hits      []Hit    `json:"hits,omitempty"`
	Changes   []Change `json:"changes,omitempty"`
	Path      string   `json:"path,omitempty"`
	Body      string   `json:"body,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Truncated bool     `json:"truncated,omitempty"`
}

var ErrNotFound = errors.New("wiki page not found")

// cleanPage accepts only a relative Markdown path inside the Wiki.
func cleanPage(p string) (string, error) {
	p = path.Clean(strings.ReplaceAll(p, "\\", "/"))
	if p == "." || path.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || !strings.HasSuffix(p, ".md") || !utf8.ValidString(p) {
		return "", errors.New("需要 Wiki 内的 Markdown 相对路径")
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return "", errors.New("不能访问隐藏目录或文件")
		}
	}
	return p, nil
}

func git(ctx context.Context, root string, args ...string) (string, error) {
	return gitInput(ctx, root, "", args...)
}

func gitInput(ctx context.Context, root, input string, args ...string) (string, error) {
	// Fixed identity and no hooks or user configuration: the outcome must not
	// depend on what happens to be configured on the node.
	base := []string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "user.name=Relay", "-c", "user.email=relay@localhost", "-c", "core.quotePath=false", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_LITERAL_PATHSPECS=1", "LC_ALL=C.UTF-8")
	cmd.Stdin = strings.NewReader(input)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %s", args[0], strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

// ensure makes root a git repository with an index page.
func ensure(ctx context.Context, root string) error {
	if !filepath.IsAbs(root) {
		return errors.New("Wiki 目录须为绝对路径")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); errors.Is(err, fs.ErrNotExist) {
		// Inside another repository the Wiki's commits would land in that
		// repository's history and sweep up its unrelated changes.
		if top, err := git(ctx, root, "rev-parse", "--show-toplevel"); err == nil && strings.TrimSpace(top) != "" {
			return fmt.Errorf("这个目录在另一个 git 仓库（%s）里面；Wiki 需要独立的目录，请换一个路径", strings.TrimSpace(top))
		}
		if _, err := git(ctx, root, "init", "-q"); err != nil {
			return err
		}
		// Editor state and the previous Wiki implementation's bookkeeping are
		// not Wiki content. Kept out of history without adding a file to the Wiki.
		ignore := ".obsidian/workspace*\n.obsidian/cache\n.trash/\n.relay-knowledge/\n.DS_Store\n"
		if err := os.WriteFile(filepath.Join(root, ".git", "info", "exclude"), []byte(ignore), 0o644); err != nil {
			return err
		}
	}
	index := filepath.Join(root, indexPage)
	if info, err := os.Lstat(index); errors.Is(err, fs.ErrNotExist) {
		body := "# 项目 Wiki\n\n这里记录项目长期有效的事实和决定。每个主题一页，并在本页列出：\n\n- （还没有页面）\n"
		if err := os.WriteFile(index, []byte(body), 0o644); err != nil {
			return err
		}
	} else if err != nil || !info.Mode().IsRegular() {
		return errors.New("Wiki 首页必须是普通 Markdown 文件")
	}
	return commitPending(ctx, root, "建立 Wiki", "Relay", "")
}

// Record visible Markdown edits from external editors, or only the new inbox
// page when saving a note. Keep the user's staged work out of Relay commits.
func commitPending(ctx context.Context, root, message, author, only string) error {
	status, err := git(ctx, root, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames")
	if err != nil {
		return err
	}
	var fresh, changed strings.Builder
	for entry := range strings.SplitSeq(status, "\x00") {
		if len(entry) < 4 {
			continue
		}
		state, name := entry[:2], entry[3:]
		if only != "" && name != only {
			continue
		}
		if cleaned, err := cleanPage(name); err != nil || cleaned != name {
			continue
		}
		switch state {
		case " D": // deleted outside Relay
			// A file replaced by a directory would make Git expand the
			// pathspec to every staged descendant of that directory.
			if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, fs.ErrNotExist) {
				continue
			}
		case "??", " M", " A":
			if err := checkPage(root, name); err != nil {
				continue
			}
			if state == "??" {
				fresh.WriteString(name + "\x00")
			}
		default:
			continue
		}
		changed.WriteString(name + "\x00")
	}
	if changed.Len() == 0 {
		return nil
	}
	// --only takes working-tree content, but requires new paths in the
	// index first. Literal NUL-delimited paths also handle spaces and globs.
	if fresh.Len() != 0 {
		if _, err := gitInput(ctx, root, fresh.String(), "add", "--intent-to-add", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return err
		}
	}
	if author == "" {
		author = "未记录"
	}
	_, err = gitInput(ctx, root, changed.String(), "commit", "--only", "-q", "-m", message, "--author", author+" <relay@localhost>", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

func wikiSubdir(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, ".git"))
	return errors.Is(err, fs.ErrNotExist)
}

// os.OpenRoot guards against escapes. Exclude links even when they point to
// another file inside the root, and don't descend into another repository.
func checkPage(root, name string) error {
	dir := root
	for _, part := range strings.Split(path.Dir(name), "/") {
		if part == "." {
			continue
		}
		dir = filepath.Join(dir, part)
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() || !wikiSubdir(dir) {
			return ErrNotFound
		}
	}
	if info, err := os.Lstat(filepath.Join(dir, path.Base(name))); err != nil || !info.Mode().IsRegular() {
		return ErrNotFound
	}
	return nil
}

func pages(root string) ([]Page, bool, error) {
	out, truncated := []Page{}, false
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || !wikiSubdir(p)) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".md") || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if len(out) >= maxPages {
			truncated = true
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		name := filepath.ToSlash(rel)
		if cleaned, err := cleanPage(name); err != nil || cleaned != name {
			return nil
		}
		out = append(out, Page{Path: name, Size: info.Size(), Modified: info.ModTime().UTC()})
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, truncated, err
}

func readPage(root, page string) (string, bool, error) {
	if err := checkPage(root, page); err != nil {
		return "", false, err
	}
	dir, err := os.OpenRoot(root) // refuses paths that leave the Wiki, including through symlinks
	if err != nil {
		return "", false, err
	}
	defer dir.Close()
	f, err := dir.Open(page)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, ErrNotFound
		}
		return "", false, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return "", false, err
	}
	n := len(buf)
	truncated := n > maxFile
	if truncated {
		n = maxFile
		for n > 0 && !utf8.Valid(buf[:n]) {
			n--
		}
	}
	return string(buf[:n]), truncated, nil
}

func history(ctx context.Context, root, page string, limit int) ([]Change, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []string{"log", fmt.Sprintf("-%d", limit), "--name-only", "--pretty=format:%x1e%H%x1f%an%x1f%aI%x1f%s"}
	if page != "" {
		args = append(args, "--", page)
	}
	out, err := git(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	changes := []Change{}
	for _, record := range strings.Split(out, "\x1e") {
		head, files, _ := strings.Cut(strings.TrimSpace(record), "\n")
		fields := strings.Split(head, "\x1f")
		if len(fields) != 4 {
			continue
		}
		at, _ := time.Parse(time.RFC3339, fields[2])
		change := Change{Commit: fields[0], Author: fields[1], At: at.UTC(), Subject: fields[3]}
		for _, file := range strings.Split(files, "\n") {
			if file = strings.TrimSpace(file); file != "" {
				change.Files = append(change.Files, file)
			}
		}
		changes = append(changes, change)
	}
	return changes, nil
}

func validCommit(id string) bool {
	if len(id) < 7 || len(id) > 64 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func Execute(ctx context.Context, c Call) (Result, error) {
	result := Result{Protocol: Protocol}
	root := filepath.Clean(c.Root)
	if !filepath.IsAbs(root) || root == "/" {
		return result, errors.New("Wiki 目录须为绝对路径")
	}
	if c.Operation == "init" {
		return result, ensure(ctx, root)
	}
	if _, err := os.Stat(filepath.Join(root, ".git")); err != nil {
		return result, errors.New("Wiki 目录还没有准备好；请项目所有者或管理员打开 Wiki 设置并保存一次")
	}
	var err error
	switch c.Operation {
	case "tree":
		// Opening the Wiki is when edits made in Obsidian get recorded.
		if err = commitPending(ctx, root, "未提交的修改", "", ""); err != nil {
			return result, err
		}
		fallthrough
	case "preview": // Resolving citations in a conversation must be read-only.
		result.Pages, result.Truncated, err = pages(root)
	case "read":
		var page string
		if page, err = cleanPage(c.Path); err != nil {
			return result, err
		}
		result.Path = page
		result.Body, result.Truncated, err = readPage(root, page)
	case "search":
		result.Hits, err = search(root, c.Query, c.Limit)
	case "history":
		page := ""
		if c.Path != "" {
			if page, err = cleanPage(c.Path); err != nil {
				return result, err
			}
		}
		if err = commitPending(ctx, root, "未提交的修改", "", ""); err != nil {
			return result, err
		}
		result.Changes, err = history(ctx, root, page, c.Limit)
	case "show":
		if !validCommit(c.Commit) {
			return result, errors.New("无效的修改记录")
		}
		result.Commit = c.Commit
		result.Body, err = git(ctx, root, "show", "--stat", "--patch", "--format=%an %aI%n%s%n", c.Commit)
		if len(result.Body) > maxPatch {
			cut := maxPatch
			for cut > 0 && !utf8.ValidString(result.Body[:cut]) {
				cut--
			}
			result.Body, result.Truncated = result.Body[:cut], true
		}
	case "note":
		// A note saved from a private chat: a new file in the inbox, never an
		// edit of an existing page.
		if strings.TrimSpace(c.Body) == "" || len(c.Body) > maxFile {
			return result, errors.New("内容为空或过长")
		}
		name := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '-' {
				return r
			}
			return -1
		}, strings.ToLower(c.Path))
		if name == "" {
			return result, errors.New("缺少记录标识")
		}
		page := path.Join(inboxDir, time.Now().UTC().Format("2006-01-02")+"-"+name+".md")
		inbox := filepath.Join(root, inboxDir)
		if err = os.MkdirAll(inbox, 0o755); err != nil {
			return result, err
		}
		if info, err := os.Lstat(inbox); err != nil || !info.IsDir() || !wikiSubdir(inbox) {
			return result, errors.New("笔记目录必须在 Wiki 内")
		}
		dir, err := os.OpenRoot(root)
		if err != nil {
			return result, err
		}
		defer dir.Close()
		f, err := dir.OpenFile(page, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if errors.Is(err, fs.ErrExist) && checkPage(root, page) == nil {
			result.Path = page // the same note saved twice
			return result, nil
		}
		if err != nil {
			return result, err
		}
		_, writeErr := f.WriteString(c.Body)
		if err = errors.Join(writeErr, f.Close()); err != nil {
			_ = dir.Remove(page)
			return result, err
		}
		result.Path = page
		return result, commitPending(ctx, root, c.Message, c.Author, page)
	case "revert":
		if !validCommit(c.Commit) {
			return result, errors.New("无效的修改记录")
		}
		if err = commitPending(ctx, root, "未提交的修改", "", ""); err != nil {
			return result, err
		}
		if _, err = git(ctx, root, "revert", "--no-edit", c.Commit); err != nil {
			_, _ = git(ctx, root, "revert", "--abort")
			return result, errors.New("这次修改之后同一处又被改过，无法自动撤销；请在节点上手工处理")
		}
		// Record who undid it; git's default message names only the commit.
		_, err = git(ctx, root, "commit", "-q", "--only", "--amend", "--no-edit", "--author", c.Author+" <relay@localhost>")
	default:
		return result, errors.New("不支持的 Wiki 操作")
	}
	return result, err
}
