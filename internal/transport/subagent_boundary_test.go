package transport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestNetworkRejectsDirectSubagentControlAndPreservesObservation(t *testing.T) {
	_, n, _, id, httpSrv := fixture(t)
	if _, err := n.ListSubagents(context.Background(), id); err != nil {
		t.Fatalf("list subagents failed: %v", err)
	}
	for _, op := range []string{"subagent_message", "subagent_steer", "subagent_cancel"} {
		body := fmt.Sprintf(`{"version":"v1","id":"direct","op":%q,"args":{"session":%q,"worker":"worker-1","input":"direct"}}`, op, id)
		req, err := http.NewRequest("POST", httpSrv.URL+"/v1/rpc", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+n.Token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		decodeErr := json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("%s succeeded over transport", op)
		}
		if decodeErr != nil || out.Error == nil || !strings.Contains(out.Error.Message, "unknown operation") {
			t.Fatalf("%s response status=%d error=%+v decode=%v", op, resp.StatusCode, out.Error, decodeErr)
		}
	}
	items, err := n.ListSubagents(context.Background(), id)
	if err != nil || len(items) != 0 {
		t.Fatalf("observation after rejected control = %+v err=%v", items, err)
	}
}
