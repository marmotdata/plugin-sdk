package filesource

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

// repository makes a Git repository with the given files and symbolic links.
func repository(t *testing.T, files, links map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{InitOptions: git.InitOptions{DefaultBranch: plumbing.Main}})
	if err != nil {
		t.Fatal(err)
	}
	tree, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	put := func(name string, write func(path string) error) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := write(path); err != nil {
			t.Fatal(err)
		}
		if _, err := tree.Add(name); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range files {
		put(name, func(path string) error { return os.WriteFile(path, []byte(content), 0o600) })
	}
	for name, target := range links {
		put(name, func(path string) error { return os.Symlink(target, path) })
	}
	if _, err := tree.Commit("files", &git.CommitOptions{Author: &object.Signature{Name: "test"}}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestGitLinksThatLeadOutAreRemoved(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	up := "../../../../../../../../../../../.."
	repo := repository(t,
		map[string]string{"docs/guide.md": "guide", "shared/terms.md": "terms"},
		map[string]string{
			"docs/terms.md":  "../shared/terms.md",
			"docs/shared":    "../shared",
			"docs/absolute":  secret,
			"docs/relative":  up + secret,
			"docs/chain":     "relative",
			"docs/directory": up + outside,
			"docs/nowhere":   "gone.md",
			"docs/history":   "../.git/config",
		})

	path, cleanup, err := ResolveFilePath(context.Background(), nil, "git::file://"+repo+"//docs")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for name, want := range map[string]string{"guide.md": "guide", "terms.md": "terms", "shared/terms.md": "terms"} {
		if got, err := os.ReadFile(filepath.Join(path, name)); err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	for _, name := range []string{"absolute", "relative", "chain", "directory", "nowhere", "history", "../.git"} {
		if _, err := os.Lstat(filepath.Join(path, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", name, err)
		}
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("the target of a link was touched: %v", err)
	}
}

func TestGitPathsThatLeadOutAreRefused(t *testing.T) {
	repo := repository(t, map[string]string{"docs/guide.md": "guide"}, map[string]string{"out": "/"})
	for _, path := range []string{"..", "../..", "docs/../../x", "/../x"} {
		if _, _, err := ResolveFilePath(context.Background(), nil, "git::file://"+repo+"//"+path); err == nil {
			t.Errorf("the path %q was accepted", path)
		}
		fsc := &FileSourceConfig{SourceType: "git", GitSource: &GitSourceConfig{URL: "file://" + repo, Path: path}}
		if _, _, err := ResolveFilePath(context.Background(), fsc, ""); err == nil {
			t.Errorf("git_source.path %q was accepted", path)
		}
	}
	// A path through a link that leads out finds nothing.
	path, cleanup, err := ResolveFilePath(context.Background(), nil, "git::file://"+repo+"//out/etc")
	if err == nil {
		defer cleanup()
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s is reachable", path)
		}
	}
}

func TestS3KeysThatLeadOutAreRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		key string
		ok  bool
	}{
		"inside":   {"docs/a/guide.md", true},
		"doubled":  {"docs//guide.md", true},
		"dots":     {"docs/v1..2.md", true},
		"climbing": {"docs/../../escaped.md", false},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Has("list-type") {
					_, _ = w.Write([]byte(`<ListBucketResult><Contents><Key>` + tc.key + `</Key></Contents></ListBucketResult>`))
					return
				}
				_, _ = w.Write([]byte("content"))
			}))
			defer server.Close()
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			fsc := &FileSourceConfig{S3Source: &S3SourceConfig{}}
			fsc.S3Source.Credentials.ID, fsc.S3Source.Credentials.Secret = "id", "secret"
			fsc.S3Source.Credentials.Region, fsc.S3Source.Credentials.Endpoint = "eu-west-1", server.URL
			_, cleanup, err := ResolveFilePath(context.Background(), fsc, "s3://bucket/docs/")
			if (err == nil) != tc.ok {
				t.Fatalf("got %v", err)
			}
			cleanup()
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("left behind: %v", left)
			}
		})
	}
}
