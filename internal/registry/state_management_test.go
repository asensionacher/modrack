package registry

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestStateManagement(t *testing.T) {
	dsn := os.Getenv("TFPLATFORM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TFPLATFORM_TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	adminDB, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer adminDB.Close()
	schema := fmt.Sprintf("state_management_%d", time.Now().UnixNano())
	if _, err := adminDB.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer adminDB.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := &tfstate.Store{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	workspace, err := store.Create(ctx, "team", "example")
	if err != nil {
		t.Fatal(err)
	}
	owner := [32]byte{1}
	if _, err := store.Lock(ctx, workspace.ID, owner); err != nil {
		t.Fatal(err)
	}
	content := []byte(`{"version":4,"terraform_version":"1.5.7","lineage":"test-lineage","serial":1,"outputs":{},"resources":[],"check_results":null}`)
	sum := md5.Sum(content)
	version, err := store.Save(ctx, workspace.ID, owner, tfstate.Version{Lineage: "test-lineage", Serial: 1, MD5: hex.EncodeToString(sum[:]), Contents: content}, false, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Unlock(ctx, workspace.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	reader, writer, other, global := strings.Repeat("r", 40), strings.Repeat("w", 40), strings.Repeat("x", 40), strings.Repeat("a", 40)
	authenticator, err := auth.New(fmt.Sprintf(`[{"token":%q,"role":"reader","namespace":"team"},{"token":%q,"role":"publisher","namespace":"team"},{"token":%q,"role":"publisher","namespace":"other"},{"token":%q,"role":"admin","namespace":"*"}]`, reader, writer, other, global))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(Server{Store: &memoryStore{}, Auth: authenticator, States: store}.Routes())
	defer server.Close()
	path := "/api/v1/states/" + workspace.ID
	call := func(method, path, token string, body []byte, expectedVersion string, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-State-Version", expectedVersion)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s %s: got %d want %d: %s (%v)", method, path, res.StatusCode, want, data, err)
		}
		return data
	}
	call("GET", path+"/content", reader, nil, "", 404)
	call("GET", path+"/content", other, nil, "", 404)
	if got := call("GET", path+"/content", global, nil, "", 200); !bytes.Equal(got, content) {
		t.Fatal("downloaded state differs")
	}
	var listed []tfstate.Workspace
	if err := json.Unmarshal(call("GET", "/api/v1/states", reader, nil, "", 200), &listed); err != nil || len(listed) != 1 || listed[0].CreatedBy != "alice" {
		t.Fatalf("state list creator: %+v %v", listed, err)
	}
	call("DELETE", path, reader, nil, "", 404)
	call("DELETE", path+"/purge", reader, nil, "", 404)
	call("DELETE", path+"/purge", other, nil, "", 404)
	call("DELETE", path+"/purge", global, nil, "", 409)
	call("PUT", path+"/content", writer, content, version.ID, 409)
	edited := []byte(strings.Replace(string(content), `"serial":1`, `"serial":2`, 1))
	call("PUT", path+"/content", writer, []byte(`{"version":4}`), version.ID, 422)
	call("PUT", path+"/content", writer, []byte(strings.Replace(string(edited), `"test-lineage"`, `"different"`, 1)), version.ID, 409)
	call("PUT", path+"/content", writer, edited, "stale-version", 409)
	call("PUT", path+"/content", writer, edited, version.ID, 200)
	if _, err := store.Version(ctx, workspace.ID, version.ID); err != nil {
		t.Fatalf("overwriting lost original version: %v", err)
	}
	current, err := store.Current(ctx, workspace.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Lock(ctx, workspace.ID, owner); err != nil {
		t.Fatal(err)
	}
	call("DELETE", path, writer, nil, "", 409)
	call("DELETE", path+"/purge", writer, nil, "", 409)
	call("PUT", path+"/content", writer, edited, current.ID, 409)
	if _, err := store.Unlock(ctx, workspace.ID, owner, false); err != nil {
		t.Fatal(err)
	}
	call("POST", path+"/convert", writer, nil, "", 404)
	call("DELETE", path, writer, nil, "", 200)
	call("GET", "/tfe/v2/workspaces/"+workspace.ID+"/current-state-version", reader, nil, "", 404)
	call("GET", path+"/content", writer, nil, "", 404)
	call("POST", "/tfe/v2/organizations/team/workspaces", writer, []byte(`{"data":{"type":"workspaces","attributes":{"name":"example"}}}`), "", 409)
	call("POST", path+"/restore", other, nil, "", 404)
	call("POST", path+"/restore", global, nil, "", 200)
	if got := call("GET", path+"/content", writer, nil, "", 200); !bytes.Equal(got, edited) {
		t.Fatal("restored state differs")
	}
	restored, err := store.Get(ctx, "team", "example")
	if err != nil || restored.CreatedBy != "alice" {
		t.Fatalf("editing or restore changed creator: %+v %v", restored, err)
	}
	current, err = store.Current(ctx, workspace.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := []byte(strings.Replace(string(edited), `"serial":2`, `"serial":3`, 1))
	statuses := make(chan int, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequest("PUT", server.URL+path+"/content", bytes.NewReader(next))
			if err != nil {
				statuses <- 0
				return
			}
			req.Header.Set("Authorization", "Bearer "+writer)
			req.Header.Set("X-State-Version", current.ID)
			res, err := server.Client().Do(req)
			if err != nil {
				statuses <- 0
				return
			}
			res.Body.Close()
			statuses <- res.StatusCode
		}()
	}
	wg.Wait()
	close(statuses)
	counts := map[int]int{}
	for status := range statuses {
		counts[status]++
	}
	if counts[200] != 1 || counts[409] != 1 {
		t.Fatalf("concurrent update statuses: %v", counts)
	}
	call("DELETE", path, writer, nil, "", 200)
	call("DELETE", path+"/purge", reader, nil, "", 404)
	call("DELETE", path+"/purge", other, nil, "", 404)
	_, err = pool.Exec(ctx, `CREATE FUNCTION refuse_workspace_delete() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'test rollback'; END $$;
CREATE TRIGGER refuse_workspace_delete BEFORE DELETE ON state_workspaces FOR EACH ROW EXECUTE FUNCTION refuse_workspace_delete()`)
	if err != nil {
		t.Fatal(err)
	}
	call("DELETE", path+"/purge", writer, nil, "", 500)
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM state_versions WHERE workspace_id=$1`, workspace.ID).Scan(&count); err != nil || count < 2 {
		t.Fatalf("failed purge lost versions: count=%d err=%v", count, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER refuse_workspace_delete ON state_workspaces`); err != nil {
		t.Fatal(err)
	}
	call("DELETE", path+"/purge", writer, nil, "", 200)
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM state_versions WHERE workspace_id=$1`, workspace.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("purge left versions: count=%d err=%v", count, err)
	}
	call("POST", path+"/restore", global, nil, "", 404)
	call("DELETE", path+"/purge", writer, nil, "", 404)
	recreated, err := store.Create(ctx, "team", "example")
	if err != nil || recreated.ID == workspace.ID {
		t.Fatalf("workspace name was not released: %+v %v", recreated, err)
	}
	recreatedPath := "/api/v1/states/" + recreated.ID
	call("DELETE", recreatedPath, writer, nil, "", 200)
	call("DELETE", recreatedPath+"/purge", global, nil, "", 200)
}
