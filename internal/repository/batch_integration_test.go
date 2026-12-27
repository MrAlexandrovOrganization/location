package repository_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"location/internal/handler"
	"location/internal/migrate"
	"location/internal/repository"
	"location/internal/service"
	"location/migrations"
)

func TestBatchPreservesSingleRequestIdentityAndLostAcknowledgements(t *testing.T) {
	db := isolatedPostgres(t)
	ctx := context.Background()
	if err := migrate.Run(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	repo := repository.NewPostgres(db)
	h := handler.New(service.New(repo, nil, 100))
	mux := http.NewServeMux()
	hash := sha256.Sum256([]byte("synthetic-token"))
	h.RegisterMeasurements(mux, hash[:])
	h.RegisterBatches(mux, hash[:])
	id := "e377ab20-b1ee-4ddb-971a-033de66c6fb9"
	second := "914ed933-a5fb-405f-b688-0420324c4ae5"
	raw := "{ \"schema_version\":2, \"latitude\":\"NaN\", \"extras\":{\"synthetic\":\"Тест\"} }\n"
	call := func(method, path string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		r.Header.Set("Authorization", "Bearer synthetic-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	if w := call("PUT", "/mobile/measurements/"+id, []byte(raw)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	encode := func(first string) []byte {
		b, _ := json.Marshal(map[string]any{"points": []map[string]string{{"id": id, "format": "measurement", "payload": first}, {"id": second, "format": "measurement", "payload": raw}}})
		return b
	}
	// Discard the first batch response, then retry the identical original strings.
	for range 2 {
		w := call("POST", "/mobile/batches", encode(raw))
		if w.Code != 200 || strings.Count(w.Body.String(), `"stored":true`) != 2 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	sum := sha256.Sum256([]byte(raw))
	for _, key := range []string{id, second} {
		p, err := repo.Get(ctx, key)
		if err != nil || p.RawSHA256 != hex.EncodeToString(sum[:]) {
			t.Fatal("retry changed original measurement", err)
		}
	}
	w := call("POST", "/mobile/batches", encode(strings.TrimSpace(raw)))
	if !strings.Contains(w.Body.String(), `"status":409`) {
		t.Fatal("different original bytes accepted", w.Body.String())
	}
}

func TestAndroidBacklogThroughBatchEndpoint(t *testing.T) {
	db := isolatedPostgres(t)
	ctx := t.Context()
	if err := migrate.Run(ctx, db, migrations.FS); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	hash := sha256.Sum256([]byte("synthetic-token"))
	handler.New(service.New(repository.NewPostgres(db), nil, 100)).RegisterBatches(mux, hash[:])
	start := time.Now()
	const total = 1250
	base := start.UTC().Truncate(time.Second).Add(-96 * time.Hour)
	type item struct {
		ID      string `json:"id"`
		Format  string `json:"format"`
		Payload string `json:"payload"`
	}
	queue := make([]item, total)
	for i := range queue {
		raw := fmt.Sprintf(`{"schema_version":2,"collected_at_ms":%d,"collected_elapsed_realtime_ns":%d,"elapsed_realtime_ns":%d,"provider":"gps","latitude":10,"longitude":20,"accuracy":5,"installation_id":"e03f3676-049d-4b45-b46c-95501b94aef1","boot_count":3}`, base.Add(time.Duration(i)*time.Minute).UnixMilli(), int64(i)*int64(time.Minute), int64(i)*int64(time.Minute))
		queue[i] = item{uuid.NewString(), "measurement", raw}
	}
	calls := 0
	for len(queue) > 0 {
		batch := queue[:min(len(queue), 100)]
		b, err := json.Marshal(map[string][]item{"points": batch})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("POST", "/mobile/batches", bytes.NewReader(b))
		r.Header.Set("Authorization", "Bearer synthetic-token")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		calls++
		if calls == 1 {
			if w.Code != 200 || strings.Count(w.Body.String(), `"stored":true`) == 0 {
				t.Fatal("expected a committed batch before losing response")
			}
			continue // Lose the response after COMMIT.
		}
		var body struct {
			Results []struct {
				ID     string
				Stored bool
				Status int
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Results) == 0 || len(body.Results) > len(batch) {
			t.Fatal(w.Code, w.Body.String())
		}
		for i, ack := range body.Results {
			if !ack.Stored || ack.Status != 200 || ack.ID != batch[i].ID {
				t.Fatalf("invalid ack at %d/%d", calls, i)
			}
		}
		queue = queue[len(body.Results):]
	}
	var n, visible, distinctTimes int
	var first, last time.Time
	err := db.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE NOT hidden), count(DISTINCT recorded_at), min(recorded_at), max(recorded_at) FROM locations`).Scan(&n, &visible, &distinctTimes, &first, &last)
	if err != nil || n != total || visible != total || distinctTimes != total || !first.Equal(base) || !last.Equal(base.Add((total-1)*time.Minute)) {
		t.Fatal(n, visible, distinctTimes, first, last, err)
	}
	t.Logf("%d unique points, %d requests including lost response, %s", n, calls, time.Since(start))
}
