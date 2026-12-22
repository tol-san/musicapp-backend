package search

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

type testTransport struct{ http.Handler }

func (h testTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Result(), nil
}

func TestLookup(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/multi-search" || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("bad endpoint or key")
		}
		var req struct {
			Queries []struct {
				IndexUID, Q   string
				Limit, Offset int
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Queries) != 3 {
			t.Error("bad queries")
			return
		}
		for i, q := range req.Queries {
			if q.IndexUID != indexes[i].name || q.Q != "ស្នេហា" || q.Limit != 2 || q.Offset != 5 {
				t.Errorf("bad query %+v", q)
			}
		}
		fmt.Fprint(w, `{"results":[{"indexUid":"tracks","hits":[{"id":7},{"id":3}]},{"indexUid":"artists","hits":[]},{"indexUid":"albums","hits":[{"id":1}]}]}`)
	})

	m := meili{url: "http://meilisearch:7700", client: http.Client{Transport: testTransport{handler}}, key: "test"}
	got, err := m.lookup(t.Context(), "ស្នេហា", 2, 5)
	if err != nil || !reflect.DeepEqual(got, [3][]int64{{7, 3}, {}, {1}}) {
		t.Fatalf("%v %v", got, err)
	}
}

func TestReconcile(t *testing.T) {
	var calls []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch r.Method + " " + r.URL.Path {
		case "GET /indexes/tracks/documents":
			fmt.Fprint(w, `{"results":[{"id":1,"title":"same"},{"id":2,"title":"old"},{"id":3,"title":"removed"}],"total":3}`)
		case "POST /indexes/tracks/documents/delete-batch":
			var ids []int64
			if json.NewDecoder(r.Body).Decode(&ids) != nil || !reflect.DeepEqual(ids, []int64{3}) {
				t.Error(ids)
			}
			fmt.Fprint(w, `{"taskUid":4}`)
		case "POST /indexes/tracks/documents":
			var docs []document
			if json.NewDecoder(r.Body).Decode(&docs) != nil || !reflect.DeepEqual(docs, []document{{ID: 2, Title: "new"}}) {
				t.Error(docs)
			}
			fmt.Fprint(w, `{"taskUid":5}`)
		case "GET /tasks/4", "GET /tasks/5":
			fmt.Fprint(w, `{"status":"succeeded"}`)
		default:
			t.Error(r.URL.Path)
		}
	})

	m := meili{url: "http://meilisearch:7700", client: http.Client{Transport: testTransport{handler}}}
	if err := m.reconcile(t.Context(), "tracks", []document{{ID: 1, Title: "same"}, {ID: 2, Title: "new"}}); err != nil || len(calls) != 5 {
		t.Fatal(err, calls)
	}
}

func TestLookupErrors(t *testing.T) {
	for _, status := range []int{200, 503} {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status); fmt.Fprint(w, `{"results":[]}`) })
		m := meili{url: "http://meilisearch:7700", client: http.Client{Transport: testTransport{handler}}}
		if _, err := m.lookup(t.Context(), "song", 5, 0); err == nil {
			t.Error("expected fallback on invalid response")
		}

	}
}

func TestEmptyIndexBootstrap(t *testing.T) {
	var created bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/indexes/albums/documents":
			w.WriteHeader(404)
			fmt.Fprint(w, `{"code":"index_not_found"}`)
		case "/indexes":
			var req struct{ UID, PrimaryKey string }
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.UID != "albums" || req.PrimaryKey != "id" {
				t.Error("invalid bootstrap")
			}
			created = true
			fmt.Fprint(w, `{"taskUid":9}`)
		case "/tasks/9":
			fmt.Fprint(w, `{"status":"succeeded"}`)
		default:
			t.Error(r.URL.Path)
		}
	})
	m := meili{url: "http://meilisearch:7700", client: http.Client{Transport: testTransport{handler}}}
	if err := m.reconcile(t.Context(), "albums", nil); err != nil || !created {
		t.Fatalf("created=%v err=%v", created, err)
	}
}

func TestRejectInvalidSearch(t *testing.T) {
	h := NewHandler(NewService(nil))
	for _, params := range []string{"q=a", "q=%ff%ff", "q=ab&q=cd", "q=ab&limit=0", "q=ab&limit=51", "q=ab&offset=-1", "q=ab&offset=999&limit=2", "q=ab&offset=1&offset=2"} {
		w := httptest.NewRecorder()
		h.search(w, httptest.NewRequest("GET", "/search?"+params, nil))
		if w.Code != 400 {
			t.Fatalf("%s: %d", params, w.Code)
		}
	}
}
