package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// releasesCmd implements, for CI:
//
//	errorlens releases set-commits --release web@1.2.3 [--from <previous release's commit>] [--repo acme/web]
//	errorlens releases deploy --release web@1.2.3 --env production [--name "deploy #42"] [--deploy-url https://ci/...]
//
// set-commits reads the commits from the git repository in the current directory: from --from (exclusive) to
// HEAD, or the last 50 when --from is not given. Server, token, org and project come from flags or
// ERRORLENS_URL, ERRORLENS_AUTH_TOKEN, ERRORLENS_ORG and ERRORLENS_PROJECT.
func releasesCmd(args []string) error {
	if len(args) == 0 || (args[0] != "set-commits" && args[0] != "deploy") {
		return errors.New("usage: errorlens releases set-commits|deploy [flags]")
	}
	sub := args[0]
	fs := flag.NewFlagSet("releases "+sub, flag.ContinueOnError)
	base := fs.String("url", os.Getenv("ERRORLENS_URL"), "ErrorLens server URL (or ERRORLENS_URL)")
	token := fs.String("token", os.Getenv("ERRORLENS_AUTH_TOKEN"), "API token (or ERRORLENS_AUTH_TOKEN)")
	org := fs.String("org", os.Getenv("ERRORLENS_ORG"), "organization slug (or ERRORLENS_ORG)")
	project := fs.String("project", os.Getenv("ERRORLENS_PROJECT"), "project slug (or ERRORLENS_PROJECT)")
	release := fs.String("release", os.Getenv("ERRORLENS_RELEASE"), "release version, as the SDK sends it (or ERRORLENS_RELEASE)")
	from := fs.String("from", "", "set-commits: the commit the previous release was built from (exclusive)")
	repo := fs.String("repo", "", "set-commits: repository name, e.g. acme/web (default: from the origin remote)")
	limit := fs.Int("limit", 50, "set-commits: most commits to send without --from")
	env := fs.String("env", "", "deploy: environment, e.g. production")
	name := fs.String("name", "", "deploy: a name for this deploy")
	deployURL := fs.String("deploy-url", "", "deploy: link to the deploy, e.g. the CI run")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *base == "" || *token == "" || *org == "" || *project == "" || *release == "" {
		fs.Usage()
		return errors.New("--url, --token, --org, --project and --release are required")
	}
	endpoint := fmt.Sprintf("%s/api/0/organizations/%s/projects/%s/releases/%s/",
		strings.TrimRight(*base, "/"), url.PathEscape(*org), url.PathEscape(*project), url.PathEscape(*release))

	if sub == "deploy" {
		if *env == "" {
			return errors.New("--env is required")
		}
		body := map[string]string{"environment": *env, "name": *name, "url": *deployURL, "dateFinished": time.Now().UTC().Format(time.RFC3339)}
		if err := postJSON(endpoint+"deploys", *token, body, nil); err != nil {
			return err
		}
		fmt.Printf("Recorded deploy of %s to %s.\n", *release, *env)
		return nil
	}

	if *repo == "" {
		*repo = repoFromRemote()
	}
	commits, err := gitCommits(*from, *limit, *repo)
	if err != nil {
		return err
	}
	if len(commits) == 0 {
		return errors.New("no commits found")
	}
	var out struct {
		Commits  int     `json:"commits"`
		Resolved []int64 `json:"resolved"`
	}
	if err := postJSON(endpoint+"commits", *token, map[string]any{"commits": commits}, &out); err != nil {
		return err
	}
	fmt.Printf("Sent %d commits for release %s.\n", out.Commits, *release)
	if len(out.Resolved) > 0 {
		fmt.Printf("Resolved issues: %v\n", out.Resolved)
	}
	return nil
}

// repoFromRemote turns the origin remote (https or ssh) into owner/name.
func repoFromRemote() string {
	b, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	r := strings.TrimSuffix(strings.TrimSpace(string(b)), ".git")
	if i := strings.Index(r, "://"); i >= 0 {
		r = r[i+3:]
		if j := strings.Index(r, "/"); j >= 0 {
			r = r[j+1:]
		}
	} else if i := strings.Index(r, ":"); i >= 0 { // git@github.com:acme/web
		r = r[i+1:]
	}
	return strings.Trim(r, "/")
}

type gitCommit struct {
	ID          string `json:"id"`
	Repository  string `json:"repository,omitempty"`
	Message     string `json:"message"`
	AuthorName  string `json:"author_name"`
	AuthorEmail string `json:"author_email"`
	Timestamp   string `json:"timestamp"`
	PatchSet    []struct {
		Path string `json:"path"`
		Type string `json:"type"`
	} `json:"patch_set"`
}

func gitCommits(from string, limit int, repo string) ([]gitCommit, error) {
	const sep = "\x1e"
	if limit < 1 || limit > 1000 {
		limit = 1000
	}
	args := []string{"log", "--no-merges", "--name-status", "--format=" + sep + "%H%x1f%an%x1f%ae%x1f%cI%x1f%B%x1f"}
	if from != "" {
		if strings.HasPrefix(from, "-") {
			return nil, errors.New("invalid --from")
		}
		args = append(args, from+"..HEAD")
	} else {
		args = append(args, fmt.Sprintf("-n%d", limit))
	}
	b, err := exec.Command("git", args...).Output()
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}
	var out []gitCommit
	for _, rec := range strings.Split(string(b), sep) {
		parts := strings.SplitN(rec, "\x1f", 6)
		if len(parts) < 6 {
			continue
		}
		c := gitCommit{ID: parts[0], AuthorName: parts[1], AuthorEmail: parts[2], Timestamp: parts[3], Message: strings.TrimSpace(parts[4]), Repository: repo}
		for _, line := range strings.Split(parts[5], "\n") {
			f := strings.Split(strings.TrimSpace(line), "\t")
			if len(f) < 2 || f[0] == "" || len(c.PatchSet) >= 1000 {
				continue
			}
			typ := map[byte]string{'A': "A", 'D': "D"}[f[0][0]]
			if typ == "" {
				typ = "M"
			}
			c.PatchSet = append(c.PatchSet, struct {
				Path string `json:"path"`
				Type string `json:"type"`
			}{f[len(f)-1], typ})
		}
		out = append(out, c)
		if len(out) >= 1000 {
			break
		}
	}
	return out, nil
}

func postJSON(endpoint, token string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: time.Minute}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("server responded %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}
