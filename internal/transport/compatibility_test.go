package transport

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestHelloReportsCompatibilityAndRejectsMismatchedVersions(t *testing.T) {
	_, n, _, _, server := fixture(t)
	get := func(version, token string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, server.URL+"/v1/hello?version="+version, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	resp := get(Version, "wrong")
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized hello status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = get("v999", n.Token)
	if resp.StatusCode != http.StatusUpgradeRequired {
		t.Fatalf("mismatched hello version status = %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = get(Version, n.Token)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("hello status = %d", resp.StatusCode)
	}
	defer resp.Body.Close()
	var body struct {
		Version string `json:"version"`
		Result  Hello  `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if body.Version != Version || body.Result.Protocol != Version || body.Result.Compatibility != Compatibility {
		t.Fatalf("unexpected hello: %+v", body)
	}

	post, err := http.NewRequest(http.MethodPost, server.URL+"/v1/hello?version="+Version, strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Authorization", "Bearer "+n.Token)
	resp, err = http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST hello status = %d", resp.StatusCode)
	}
}
