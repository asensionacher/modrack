package registry

import (
	"context"
	"crypto/sha256"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/tfstate"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestTerraformRemoteState(t *testing.T) {
	for _, spec := range []struct {
		name, cli string
		static    bool
		personal  bool
	}{{"terraform", "terraform", false, false}, {"tofu", "tofu", false, false}, {"tofu-static", "tofu", true, false}, {"tofu-personal", "tofu", false, true}, {"terraform-personal", "terraform", false, true}} {
		t.Run(spec.name, func(t *testing.T) { testRemoteState(t, spec.cli, spec.static, spec.personal) })
	}
}

func testRemoteState(t *testing.T, cli string, static, personal bool) {
	t.Helper()
	dsn := os.Getenv("TFPLATFORM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TFPLATFORM_TEST_DATABASE_URL is not set")
	}
	binary, err := exec.LookPath(cli)
	if err != nil {
		t.Skipf("%s is not installed", cli)
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("state_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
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
	token := strings.Repeat("o", 43)
	tokenHash := sha256.Sum256([]byte(token))
	oauth := &fakeTerraformStore{codes: map[[32]byte]fakeCode{}, tokens: map[[32]byte]string{tokenHash: "state-user"}}
	identityStore := auth.Postgres{Pool: pool}
	var personalStore auth.PersonalTokenStore
	if personal {
		if err := identityStore.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO registry_users(username,role,namespace) VALUES ('state-user','publisher','team')`); err != nil {
			t.Fatal(err)
		}
		if _, err := identityStore.CreatePersonalToken(ctx, "state-token", tokenHash, "state-user", "CI", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		delete(oauth.tokens, tokenHash)
		personalStore = identityStore
	}
	reader := strings.Repeat("r", 40)
	other := strings.Repeat("x", 40)
	peer := strings.Repeat("p", 40)
	authenticator, err := auth.New(`[{"token":"` + reader + `","role":"reader","namespace":"team"},{"token":"` + other + `","role":"publisher","namespace":"other"},{"token":"` + peer + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	host := server.Listener.Addr().String()
	server.Config.Handler = Server{Store: &memoryStore{}, Auth: authenticator, TerraformAuth: oauth, PersonalTokens: personalStore, States: store, ModuleRegistryHost: host}.Routes()
	server.StartTLS()
	defer server.Close()
	root := t.TempDir()
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("main.tf", []byte(fmt.Sprintf(`terraform {
  backend "remote" {
    hostname = %q
    organization = "team"
    workspaces { name = "example" }
  }
}
resource "terraform_data" "example" { input = "sample" }
`, host)))
	write("terraform.rc", []byte(fmt.Sprintf("credentials %q { token = %q }\n", host, token)))
	write("ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	run := func(args ...string) string {
		t.Helper()
		command := exec.CommandContext(ctx, binary, args...)
		command.Dir = root
		command.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + root, "SSL_CERT_FILE=" + filepath.Join(root, "ca.pem"),
			"CHECKPOINT_DISABLE=1"}
		if cli == "tofu" {
			credential := token
			if static {
				credential = peer
			}
			command.Env = append(command.Env, "TF_TOKEN_"+strings.ReplaceAll(host, ".", "_")+"="+credential)
		} else {
			command.Env = append(command.Env, "TF_CLI_CONFIG_FILE="+filepath.Join(root, "terraform.rc"))
		}
		output, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("%s %s: %v\n%s", cli, strings.Join(args, " "), err, output)
		}
		return string(output)
	}
	run("init", "-input=false", "-no-color")
	run("apply", "-input=false", "-auto-approve", "-no-color")
	if output := run("state", "pull"); !strings.Contains(output, `"terraform_data"`) {
		t.Fatalf("%s did not retrieve the remote state", cli)
	}
	item, err := store.Get(ctx, "team", "example")
	if err != nil || item.Locked || !item.HasState {
		t.Fatalf("state workspace: %+v %v", item, err)
	}
	expectedClient := "terraform-compatible"
	if cli == "tofu" {
		expectedClient = "opentofu"
	}
	if item.Client != expectedClient {
		t.Fatalf("reported writer = %q, want %q", item.Client, expectedClient)
	}
	expectedCreator := "state-user"
	if static {
		expectedCreator = ""
	}
	if item.CreatedBy != expectedCreator {
		t.Fatalf("creator = %q, want %q", item.CreatedBy, expectedCreator)
	}
	first, err := store.Current(ctx, item.ID)
	if err != nil {
		t.Fatal(err)
	}
	configuration, err := os.ReadFile(filepath.Join(root, "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	write("main.tf", []byte(strings.Replace(string(configuration), `input = "sample"`, `input = "updated"`, 1)))
	run("apply", "-input=false", "-auto-approve", "-no-color")
	current, err := store.Current(ctx, item.ID)
	if err != nil || current.ID == first.ID || current.Serial <= first.Serial {
		t.Fatalf("new state version: %+v %v", current, err)
	}
	item, err = store.Get(ctx, "team", "example")
	if err != nil || item.CreatedBy != expectedCreator {
		t.Fatalf("creator changed after update: %+v %v", item, err)
	}
	client := server.Client()
	call := func(method, path, bearer string) int {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	base := "/tfe/v2/workspaces/" + item.ID
	for _, spec := range []struct {
		method, path, token string
		want                int
	}{
		{"GET", base + "/current-state-version", reader, 200},
		{"GET", base + "/state/" + first.ID, reader, 200},
		{"GET", base + "/state/" + first.ID, other, 404},
		{"POST", base + "/actions/lock", reader, 404},
		{"POST", base + "/state-versions", reader, 404},
		{"GET", base + "/current-state-version", other, 404},
		{"POST", base + "/actions/lock", token, 200},
		{"POST", base + "/actions/lock", token, 409},
		{"POST", base + "/actions/unlock", reader, 404},
		{"POST", base + "/actions/unlock", peer, 409},
		{"POST", base + "/actions/unlock", token, 200},
		{"POST", base + "/actions/lock", token, 200},
		{"POST", base + "/actions/force-unlock", peer, 200},
	} {
		if got := call(spec.method, spec.path, spec.token); got != spec.want {
			t.Fatalf("%s %s = %d, want %d", spec.method, spec.path, got, spec.want)
		}
	}
	if personal {
		err = identityStore.RevokePersonalToken(ctx, "state-user", "state-token")
	} else {
		err = oauth.RevokeTerraformTokens(ctx, "state-user")
	}
	if err != nil {
		t.Fatal(err)
	}
	if got := call("GET", base+"/current-state-version", token); got != 401 {
		t.Fatalf("revoked token = %d", got)
	}
}
