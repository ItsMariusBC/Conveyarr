package aria2

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestResumeOnlyFromControl(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Params []json.RawMessage }
		json.NewDecoder(r.Body).Decode(&req)
		var options map[string]string
		json.Unmarshal(req.Params[2], &options)
		if options["continue"] != "false" || options["allow-overwrite"] != "true" {
			t.Error("aria2 could treat a sparse file as a valid prefix")
		}
		fmt.Fprint(w, `{"result":"1234567890abcdef"}`)
	}))
	defer s.Close()
	c := Client{url: s.URL, http: s.Client()}
	if _, err := c.Add(t.Context(), "http://test/file", "dir", "file", Tuning{}); err != nil {
		t.Fatal(err)
	}
}
