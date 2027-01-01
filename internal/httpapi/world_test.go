package httpapi

import (
	"azathoth-api/internal/store"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWorldServerOnly(t *testing.T) {
	m := store.NewMemory()
	const id = "04956e50-289e-438d-9ec7-5747b103ff21"
	m.AddCharacter("p", "sg", store.Character{ID: id, Level: 1, MapID: "MAP_001"})
	h := (&API{Store: m, ServerKey: "test-key", Log: slog.Default()}).Handler()
	call := func(path, key, extra string, want int) store.WorldState {
		t.Helper()
		r := httptest.NewRequest("POST", "/v1/world/"+path, strings.NewReader(fmt.Sprintf(`{"player_id":"p","region":"sg","character_id":"%s"%s}`, id, extra)))
		r.Header.Set("X-Server-Key", key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		var out store.WorldState
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const save = `,"revision":1,"level":2,"map_id":"MAP_002","save":"{\"format\":1}"`
	call("open", "", "", 401)
	call("save", "wrong", save, 401)
	if call("open", "test-key", "", 200).Revision != 1 {
		t.Fatal("initial revision")
	}
	call("save", "test-key", strings.Replace(save, "MAP_002", "", 1), 400)
	if call("save", "test-key", save, 200).Revision != 2 {
		t.Fatal("save")
	}
	call("save", "test-key", save, 409)
	w := call("open", "test-key", "", 200)
	if w.Save != `{"format":1}` || w.Level != 2 {
		t.Fatal(w)
	}
}
