package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Deployment customization (fork commit 771373c44): this self-hosted build
// disables upstream GitHub release lookups by default. Setting
// MULTICA_RELEASE_API_BASE_URL opts back into a compatible release API mirror.
func TestReleaseSourceDefaultsToDisabledReleaseLookups(t *testing.T) {
	t.Setenv(releaseAPIBaseURLEnv, "")
	t.Setenv(releaseDownloadBaseURLEnv, "")

	if got := releaseAPIBaseURL(); got != "" {
		t.Fatalf("release API base URL = %q, want disabled empty base", got)
	}
	if got := releaseAssetDownloadURL("archive.tar.gz", "v1.2.3", "https://github.example/archive.tar.gz"); got != "https://github.example/archive.tar.gz" {
		t.Fatalf("fallback download URL = %q", got)
	}

	const wantErr = "release checks are disabled in this self-hosted build; set MULTICA_RELEASE_API_BASE_URL to enable them"
	if release, err := FetchLatestRelease(); err == nil || err.Error() != wantErr {
		t.Fatalf("FetchLatestRelease() = (%v, %v), want disabled error %q", release, err, wantErr)
	}
	if release, err := fetchReleaseByTag("v1.2.3"); err == nil || err.Error() != wantErr {
		t.Fatalf("fetchReleaseByTag() = (%v, %v), want disabled error %q", release, err, wantErr)
	}
}

func TestReleaseSourceOverridesGitHub(t *testing.T) {
	t.Setenv(releaseAPIBaseURLEnv, "https://mirror.example/api/")
	t.Setenv(releaseDownloadBaseURLEnv, "https://mirror.example/releases/")

	if got := releaseAPIBaseURL(); got != "https://mirror.example/api" {
		t.Fatalf("release API base URL = %q", got)
	}
	if got := releaseAssetDownloadURL("multica-cli-1.2.3-linux-amd64.tar.gz", "v1.2.3", "https://github.example/archive.tar.gz"); got != "https://mirror.example/releases/v1.2.3/multica-cli-1.2.3-linux-amd64.tar.gz" {
		t.Fatalf("mirror download URL = %q", got)
	}
}

func TestFetchLatestReleaseUsesConfiguredAPI(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/multica-ai/multica/releases/latest" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(GitHubRelease{TagName: "v9.8.7"})
	}))
	defer server.Close()
	t.Setenv(releaseAPIBaseURLEnv, server.URL)

	got, err := FetchLatestRelease()
	if err != nil {
		t.Fatalf("FetchLatestRelease() error = %v", err)
	}
	if got.TagName != "v9.8.7" {
		t.Fatalf("release tag = %q, want v9.8.7", got.TagName)
	}
}
