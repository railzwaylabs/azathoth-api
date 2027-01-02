package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"azathoth-api/internal/store"
)

func TestWorldCheckpoint(t *testing.T) {
	const id = "04956e50-289e-438d-9ec7-5747b103ff21"
	m := store.NewMemory()
	m.AddCharacter("p", "sg", store.Character{ID: id, Level: 1, MapID: "MAP_001"})
	h := (&API{Store: m, ServerKey: "key", Log: slog.Default()}).Handler()
	call := func(path, key, extra string, status int) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/v1/world/"+path, strings.NewReader(`{"player_id":"p","region":"sg","character_id":"`+id+`"`+extra+"}"))
		req.Header.Set("X-Server-Key", key)
		resp := httptest.NewRecorder()
		h.ServeHTTP(resp, req)
		if resp.Code != status {
			t.Fatalf("%s: want %d got %d %s", path, status, resp.Code, resp.Body.String())
		}
		return resp.Body.String()
	}
	const snapshot = `,"revision":1,"level":3,"map_id":"MAP_002","save":"{\"x\":57}"`
	const payload = snapshot + `,"gameplay_revision":57`
	call("open", "key", "", 200)
	call("checkpoint", "", payload, 401)
	call("checkpoint", "wrong", payload, 401)
	for _, bad := range []string{snapshot, snapshot + `,"gameplay_revision":0`, snapshot + `,"gameplay_revision":-1`,
		strings.Replace(payload, "MAP_002", "", 1), strings.Replace(payload, `"revision":1`, `"revision":0`, 1),
		strings.Replace(payload, `"level":3`, `"level":0`, 1), strings.Replace(payload, `{\"x\":57}`, "[]", 1),
		strings.Replace(payload, `{\"x\":57}`, "{"+strings.Repeat(" ", 1<<20)+"}", 1)} {
		call("checkpoint", "key", bad, 400)
	}
	for range 2 {
		body := call("checkpoint", "key", payload, 200)
		var got map[string]int64
		if err := json.Unmarshal([]byte(body), &got); err != nil || got["revision"] != 2 || got["gameplay_revision"] != 57 {
			t.Fatal("receipt", body, err)
		}
	}
	if got := call("checkpoint", "key", strings.Replace(payload, "MAP_002", "MAP_003", 1), 409); !strings.Contains(got, "world_conflict") {
		t.Fatal(got)
	}
	body := call("open", "key", "", 200)
	var got store.WorldState
	if err := json.Unmarshal([]byte(body), &got); err != nil || got.Revision != 3 || got.Save != `{"x":57}` || got.MapID != "MAP_002" {
		t.Fatal("recovery", body, err)
	}
	call("checkpoint", "key", payload, 409)
}
