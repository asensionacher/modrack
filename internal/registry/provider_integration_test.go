package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/asensionacher/tfplatform/internal/auth"
	"github.com/asensionacher/tfplatform/internal/provider"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProviderTerraformIntegration(t *testing.T) {
	for _, cli := range []string{"terraform", "tofu"} {
		t.Run(cli, func(t *testing.T) { testProviderCLIIntegration(t, cli) })
	}
}

func testProviderCLIIntegration(t *testing.T, cli string) {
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
	schema := fmt.Sprintf("provider_test_%d", time.Now().UnixNano())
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
	if _, err := pool.Exec(ctx, `CREATE TABLE providers (
 host text NOT NULL, namespace text NOT NULL, name text NOT NULL, repository text NOT NULL,
 PRIMARY KEY(host,namespace,name));
 INSERT INTO providers VALUES ('legacy.example','team','old','https://github.com/acme/old.git')`); err != nil {
		t.Fatal(err)
	}
	store := &provider.Postgres{Pool: pool}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	legacy, err := store.Get(ctx, "legacy.example", "team", "old")
	if err != nil || legacy.DocumentationDir != "docs" {
		t.Fatalf("legacy provider documentation directory: %+v %v", legacy, err)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	artifacts, err := provider.NewArtifacts(filepath.Join(root, "artifacts"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := provider.LoadOrCreateSigningKey(filepath.Join(root, "key"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("x", 40)
	reader := strings.Repeat("r", 40)
	publisher := strings.Repeat("p", 40)
	oauthToken := strings.Repeat("o", 43)
	oauthHash := sha256.Sum256([]byte(oauthToken))
	oauth := &fakeTerraformStore{codes: map[[32]byte]fakeCode{}, tokens: map[[32]byte]string{oauthHash: "provider-test"}}
	identityStore := auth.Postgres{Pool: pool}
	if err := identityStore.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO registry_users(username,role,namespace) VALUES ('provider-test','admin','*')`); err != nil {
		t.Fatal(err)
	}
	personalToken := strings.Repeat("u", 43)
	expiringToken := strings.Repeat("e", 43)
	cliToken := strings.Repeat("c", 43)
	for id, secret := range map[string]string{"revoked": personalToken, "expired": expiringToken, "cli": cliToken} {
		hash := sha256.Sum256([]byte(secret))
		if _, err := identityStore.CreatePersonalToken(ctx, id, hash, "provider-test", id, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	authenticator, err := auth.New(`[{"token":"` + token + `","role":"admin","namespace":"*"},{"token":"` + reader + `","role":"reader","namespace":"team"},{"token":"` + publisher + `","role":"publisher","namespace":"team"}]`)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	host := server.Listener.Addr().String()
	server.Config.Handler = Server{Auth: authenticator, TerraformAuth: oauth, PersonalTokens: identityStore, Store: &memoryStore{}, Git: fakeGit{}, GitCache: &fakeGitCache{},
		Providers: store, ProviderArtifacts: artifacts, ProviderSigningKey: key, ProviderGrantKey: [32]byte{1, 2, 3}, ModuleRegistryHost: host}.Routes()
	server.StartTLS()
	defer server.Close()
	client := server.Client()
	call := func(method, path, contentType string, body io.Reader, withToken bool) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, body)
		if err != nil {
			t.Fatal(err)
		}
		if withToken {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	expect := func(response *http.Response, status int) {
		t.Helper()
		defer response.Body.Close()
		if response.StatusCode != status {
			body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
			t.Fatalf("status %d, want %d: %s", response.StatusCode, status, body)
		}
	}
	filename := fmt.Sprintf("terraform-provider-random_0.0.1_%s_%s.zip", runtime.GOOS, runtime.GOARCH)
	alternateArch := "arm64"
	if runtime.GOARCH == alternateArch {
		alternateArch = "amd64"
	}
	alternateFilename := fmt.Sprintf("terraform-provider-random_0.0.1_%s_%s.zip", runtime.GOOS, alternateArch)
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	header := &zip.FileHeader{Name: "terraform-provider-random_v0.0.1", Method: zip.Deflate}
	header.SetMode(0755)
	executable, err := writer.CreateHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	executable.Write([]byte("#!/bin/sh\nexit 0\n"))
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []struct{ host, namespace string }{{host, "team"}, {"registry.terraform.io", "hashicorp"}} {
		body := fmt.Sprintf(`{"host":%q,"namespace":%q,"name":"random","repository":"https://github.com/acme/repo.git","documentation_dir":"website/guides"}`, spec.host, spec.namespace)
		expect(call("POST", "/api/v1/providers", "application/json", strings.NewReader(body), true), 201)
		var form bytes.Buffer
		multi := multipart.NewWriter(&form)
		if err := multi.WriteField("metadata", `{"tag":"v0.0.1","protocols":["6.0"]}`); err != nil {
			t.Fatal(err)
		}
		part, err := multi.CreateFormFile("files", filename)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(archive.Bytes())
		part, err = multi.CreateFormFile("files", alternateFilename)
		if err != nil {
			t.Fatal(err)
		}
		part.Write(archive.Bytes())
		multi.Close()
		path := fmt.Sprintf("/api/v1/providers/%s/%s/random/versions", spec.host, spec.namespace)
		expect(call("POST", path, multi.FormDataContentType(), bytes.NewReader(form.Bytes()), true), 201)
		expect(call("POST", path, multi.FormDataContentType(), bytes.NewReader(form.Bytes()), true), 409)
	}
	expect(call("GET", "/v1/providers/team/random/versions", "", nil, false), 401)
	docResponse := call("GET", "/api/v1/providers/"+host+"/team/random/0.0.1/documentation", "", nil, true)
	docBody, err := io.ReadAll(docResponse.Body)
	docResponse.Body.Close()
	if err != nil || docResponse.StatusCode != 200 || !strings.Contains(string(docBody), "website/guides") {
		t.Fatalf("custom documentation directory: %d %s %v", docResponse.StatusCode, docBody, err)
	}
	expect(call("GET", "/v1/mirror/registry.terraform.io/hashicorp/missing/index.json", "", nil, true), 404)
	expect(call("GET", "/v1/mirror/registry.terraform.io/hashicorp/random/0.0.1.json", "", nil, true), 200)
	expect(call("GET", "/v1/providers/team/random/0.0.1/download/"+runtime.GOOS+"/"+alternateArch, "", nil, true), 200)
	req, err := http.NewRequest("GET", server.URL+"/v1/mirror/registry.terraform.io/hashicorp/random/index.json", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+reader)
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 404)
	response = call("GET", "/v1/providers/team/random/0.0.1/download/"+runtime.GOOS+"/"+runtime.GOARCH, "", nil, true)
	var metadata struct {
		DownloadURL string `json:"download_url"`
	}
	if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&metadata) != nil {
		t.Fatal("could not load provider package metadata")
	}
	response.Body.Close()
	response, err = client.Get(metadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !bytes.Equal(body, archive.Bytes()) {
		t.Fatalf("signed URL did not return the uploaded archive: %v", err)
	}
	req, err = http.NewRequest("GET", server.URL+"/v1/providers/team/random/0.0.1/download/"+runtime.GOOS+"/"+runtime.GOARCH, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+oauthToken)
	response, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var oauthMetadata struct {
		DownloadURL string `json:"download_url"`
	}
	if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&oauthMetadata) != nil {
		t.Fatal("Terraform login token could not resolve a package")
	}
	response.Body.Close()
	req, err = http.NewRequest("DELETE", server.URL+"/api/v1/providers/"+host+"/team/random", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+oauthToken)
	response, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 401)
	response, err = client.Get(oauthMetadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 200)
	if err := oauth.RevokeTerraformTokens(ctx, "provider-test"); err != nil {
		t.Fatal(err)
	}
	response, err = client.Get(oauthMetadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 404)
	for _, spec := range []struct {
		id, token string
		expire    bool
	}{{"revoked", personalToken, false}, {"expired", expiringToken, true}} {
		req, err := http.NewRequest("GET", server.URL+"/v1/providers/team/random/0.0.1/download/"+runtime.GOOS+"/"+runtime.GOARCH, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+spec.token)
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var personalMetadata struct {
			DownloadURL string `json:"download_url"`
		}
		if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&personalMetadata) != nil {
			t.Fatal("personal token could not resolve a package")
		}
		response.Body.Close()
		response, err = client.Get(personalMetadata.DownloadURL)
		if err != nil {
			t.Fatal(err)
		}
		expect(response, 200)
		if spec.expire {
			_, err = pool.Exec(ctx, `UPDATE personal_access_tokens SET expires_at=now()-interval '1 second' WHERE id=$1`, spec.id)
		} else {
			err = identityStore.RevokePersonalToken(ctx, "provider-test", spec.id)
		}
		if err != nil {
			t.Fatal(err)
		}
		response, err = client.Get(personalMetadata.DownloadURL)
		if err != nil {
			t.Fatal(err)
		}
		expect(response, 404)
	}
	parts := strings.Split(metadata.DownloadURL, "/")
	payload := strings.Split(parts[len(parts)-2], ".")[0]
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	var grant providerGrant
	if err != nil || json.Unmarshal(decoded, &grant) != nil {
		t.Fatal("invalid grant")
	}
	grant.Expires = time.Now().Add(-time.Minute).Unix()
	decoded, _ = json.Marshal(grant)
	payload = base64.RawURLEncoding.EncodeToString(decoded)
	mac := hmac.New(sha256.New, []byte{1, 2, 3, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	mac.Write([]byte(payload))
	expired := "/provider-artifacts/" + payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)) + "/" + grant.Filename
	expect(call("GET", expired, "", nil, false), 404)
	caPath := filepath.Join(root, "server-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	runInit := func(name, source, installation, lock string, wantSuccess bool) string {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		config := fmt.Sprintf("credentials %q { token = %q }\n%s\n", host, cliToken, installation)
		if err := os.WriteFile(filepath.Join(dir, "terraform.rc"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
		tf := fmt.Sprintf("terraform {\n required_providers {\n  random = { source = %q, version = \"0.0.1\" }\n }\n}\n", source)
		if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(tf), 0600); err != nil {
			t.Fatal(err)
		}
		if lock != "" {
			if err := os.WriteFile(filepath.Join(dir, ".terraform.lock.hcl"), []byte(lock), 0600); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "init", "-input=false", "-no-color")
		cmd.Dir = dir
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "SSL_CERT_FILE=" + caPath,
			"TF_CLI_CONFIG_FILE=" + filepath.Join(dir, "terraform.rc"), "CHECKPOINT_DISABLE=1"}
		output, err := cmd.CombinedOutput()
		if err != nil && wantSuccess {
			t.Fatalf("%s init %s: %v\n%s", cli, name, err, output)
		}
		if err == nil && !wantSuccess {
			t.Fatalf("%s init %s unexpectedly succeeded\n%s", cli, name, output)
		}
		return string(output)
	}
	runInit("private", host+"/team/random", "", "", true)
	installation := fmt.Sprintf("provider_installation {\n network_mirror { url = %q }\n}\n", server.URL+"/v1/mirror/")
	runInit("mirror", "registry.terraform.io/hashicorp/random", installation, "", true)
	badLock := `provider "registry.terraform.io/hashicorp/random" {
  version = "0.0.1"
  hashes = ["zh:0000000000000000000000000000000000000000000000000000000000000000"]
}`
	if output := runInit("bad-lock", "registry.terraform.io/hashicorp/random", installation, badLock, false); !strings.Contains(output, "checksum") {
		t.Fatalf("expected a checksum failure, got:\n%s", output)
	}
	if output := runInit("missing", "registry.terraform.io/hashicorp/missing", installation, "", false); !strings.Contains(output, "Failed to query available provider packages") {
		t.Fatalf("expected a missing provider failure, got:\n%s", output)
	}
	deletePath := "/api/v1/providers/" + host + "/team/random"
	deleteAs := func(path, bearer string) {
		t.Helper()
		req, err := http.NewRequest("DELETE", server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+bearer)
		response, err = client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
	}
	deleteAs(deletePath, reader)
	expect(response, 403)
	deleteAs("/api/v1/providers/registry.terraform.io/hashicorp/random", publisher)
	expect(response, 403)
	deleteAs(deletePath, oauthToken)
	expect(response, 401)
	item, err := store.Get(ctx, host, "team", "random")
	if err != nil {
		t.Fatal(err)
	}
	savedVersions, err := store.Versions(ctx, host, "team", "random")
	if err != nil || len(savedVersions) != 1 {
		t.Fatalf("load versions before deletion: %v %v", savedVersions, err)
	}
	deleteAs(deletePath, publisher)
	expect(response, 200)
	expect(call("GET", "/v1/providers/team/random/versions", "", nil, true), 404)
	response, err = client.Get(metadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 404)
	deleteAs(deletePath, publisher)
	expect(response, 404)
	if err := store.Register(ctx, item); err != nil {
		t.Fatal(err)
	}
	if err := store.Publish(ctx, item, savedVersions[0]); err != nil {
		t.Fatal(err)
	}
	response, err = client.Get(metadata.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	expect(response, 404)
	expect(call("GET", "/v1/mirror/registry.terraform.io/hashicorp/random/index.json", "", nil, true), 200)
	deleteAs("/api/v1/providers/registry.terraform.io/hashicorp/random", token)
	expect(response, 200)
}
