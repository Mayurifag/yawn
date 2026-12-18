package git

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

var prURLRe = regexp.MustCompile(`(https://\S+?)/(?:-/)?(?:pull|merge_requests)/[0-9]+\b`)

func extractPRLink(output, repoLink string) string {
	for _, match := range prURLRe.FindAllStringSubmatch(output, -1) {
		if match[1] == repoLink {
			return match[0]
		}
	}
	return ""
}

type RemoteInfo struct {
	Host  string
	Owner string
	Repo  string
	URL   string
}

func GenerateRepoLink(host, owner, repo string) string {
	if host == "" || owner == "" || repo == "" {
		return ""
	}
	repo = strings.TrimSuffix(repo, ".git")
	return fmt.Sprintf("https://%s/%s/%s", host, owner, repo)
}

func newRemoteInfo(host, path, rawURL string) (*RemoteInfo, error) {
	separator := strings.LastIndex(path, "/")
	if host == "" || separator <= 0 || separator == len(path)-1 {
		return nil, fmt.Errorf("invalid repository path format: %s", path)
	}
	owner, repo := path[:separator], strings.TrimSuffix(path[separator+1:], ".git")
	if repo == "" || strings.Contains(owner, "//") || (isGitHubHost(host) && strings.Contains(owner, "/")) {
		return nil, fmt.Errorf("invalid repository path format: %s", path)
	}
	return &RemoteInfo{
		Host:  host,
		Owner: owner,
		Repo:  repo,
		URL:   rawURL,
	}, nil
}

func parseGitAtSSHURL(remoteURL string) (*RemoteInfo, error) {
	u := strings.TrimPrefix(remoteURL, "git@")
	host, path, ok := strings.Cut(u, ":")
	if !ok {
		return nil, fmt.Errorf("invalid SSH URL format: %s", remoteURL)
	}
	return newRemoteInfo(host, path, remoteURL)
}

func parseParsedURL(remoteURL string) (*RemoteInfo, error) {
	parsedURL, err := url.Parse(remoteURL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse URL: %w", err)
	}
	return newRemoteInfo(parsedURL.Hostname(), strings.TrimPrefix(parsedURL.Path, "/"), remoteURL)
}

func ParseRemoteURL(remoteURL string) (*RemoteInfo, error) {
	if remoteURL == "" {
		return nil, fmt.Errorf("remote URL is empty")
	}
	if strings.HasPrefix(remoteURL, "git@") {
		return parseGitAtSSHURL(remoteURL)
	}
	return parseParsedURL(remoteURL)
}

func GeneratePRURL(host, owner, repo, branch, baseBranch string) string {
	if host == "" || owner == "" || repo == "" || branch == "" {
		return ""
	}
	if baseBranch == branch {
		return ""
	}
	if strings.Contains(host, "gitlab") {
		values := url.Values{}
		values.Set("merge_request[source_branch]", branch)
		if baseBranch != "" {
			values.Set("merge_request[target_branch]", baseBranch)
		}
		return fmt.Sprintf("https://%s/%s/%s/-/merge_requests/new?%s", host, owner, repo, values.Encode())
	}
	comparison := branch
	if baseBranch != "" {
		comparison = baseBranch + "..." + branch
	}
	return (&url.URL{
		Scheme:   "https",
		Host:     host,
		Path:     fmt.Sprintf("/%s/%s/compare/%s", owner, repo, comparison),
		RawQuery: "expand=1",
	}).String()
}

func FindPullRequestURL(gitClient GitClient, remoteURL, branch string) string {
	remote, err := ParseRemoteURL(remoteURL)
	if err != nil || !isGitHubHost(remote.Host) {
		return ""
	}
	prURL, err := gitClient.GetPullRequestURL(remoteURL, branch)
	if err != nil {
		return ""
	}
	return prURL
}

type PushResult struct {
	PRLink        string
	SuggestPRLink string
	RepoLink      string
}

func PushLinks(client GitClient, target PushTarget, output string) PushResult {
	result := PushResult{}
	remote, err := ParseRemoteURL(target.URL)
	if err != nil {
		return result
	}
	result.RepoLink = GenerateRepoLink(remote.Host, remote.Owner, remote.Repo)
	defaults := []string{target.DefaultBranch}
	if target.DefaultBranch == "" {
		defaults, _ = client.DefaultBranchCandidates(target.Remote)
	}
	if slices.Contains(defaults, target.Branch) {
		return result
	}
	result.PRLink = FindPullRequestURL(client, target.URL, target.Branch)
	if result.PRLink == "" {
		result.PRLink = extractPRLink(output, result.RepoLink)
	}
	if result.PRLink == "" && (len(defaults) > 0 || !slices.Contains(conventionalDefaultBranches, target.Branch)) {
		baseBranch, _ := client.FindBranchBaseRef(target.LocalBranch)
		result.SuggestPRLink = GeneratePRURL(remote.Host, remote.Owner, remote.Repo, target.Branch, baseBranch)
	}
	return result
}
