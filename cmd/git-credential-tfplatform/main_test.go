package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCredentialHelperUsesTerraformLogin(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".terraform.d")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "credentials.tfrc.json")
	content := `{"credentials":{"tf.registry.lan":{"token":"login-token"},"tf.registry.lan:8443":{"token":"port-token"},"other.example":{"token":"other-token"}}}`
	if err := os.WriteFile(file, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, action, host, request, want string
		env                               []string
	}{
		{"login token", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\n\n", "login-token", nil},
		{"port", "get", "tf.registry.lan:8443", "protocol=https\nhost=tf.registry.lan:8443\n\n", "port-token", nil},
		{"different port", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan:8443\n\n", "", nil},
		{"different host", "get", "tf.registry.lan", "protocol=https\nhost=other.example\n\n", "", nil},
		{"subdomain", "get", "tf.registry.lan", "protocol=https\nhost=evil.tf.registry.lan\n\n", "", nil},
		{"http", "get", "tf.registry.lan", "protocol=http\nhost=tf.registry.lan\n\n", "", nil},
		{"different username", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\nusername=alice\n\n", "", nil},
		{"environment overrides login", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\n\n", "env-token", []string{"TF_TOKEN_tf_registry_lan=env-token"}},
		{"last matching environment entry wins", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\n\n", "second", []string{"TF_TOKEN_tf.registry.lan=first", "TF_TOKEN_tf_registry_lan=second"}},
		{"empty environment suppresses login", "get", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\n\n", "", []string{"TF_TOKEN_tf_registry_lan="}},
		{"store does not write", "store", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\npassword=new\n\n", "", nil},
		{"erase does not delete login", "erase", "tf.registry.lan", "protocol=https\nhost=tf.registry.lan\n\n", "", nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			if err := serve(test.action, test.host, strings.NewReader(test.request), &output, test.env, home, "", "linux"); err != nil {
				t.Fatal(err)
			}
			want := ""
			if test.want != "" {
				want = "username=token\npassword=" + test.want + "\n\n"
			}
			if output.String() != want {
				t.Fatalf("unexpected helper output: %q", output.String())
			}
		})
	}
	after, err := os.ReadFile(file)
	if err != nil || string(after) != content {
		t.Fatal("Terraform credentials were modified")
	}
}

func TestGitUsesHelper(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "git-credential-tfplatform")
	build := exec.Command("go", "build", "-o", binary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v: %s", err, output)
	}
	configDir := filepath.Join(dir, ".terraform.d")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "credentials.tfrc.json"), []byte(`{"credentials":{"tf.registry.lan":{"token":"test-login-token"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(host string) ([]byte, error) {
		cmd := exec.Command("git", "-c", "credential.https://tf.registry.lan.helper="+binary+" --host=tf.registry.lan", "credential", "fill")
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0"}
		cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
		return cmd.Output()
	}
	output, err := call("tf.registry.lan")
	if err != nil || !bytes.Contains(output, []byte("username=token\npassword=test-login-token\n")) {
		t.Fatalf("Git did not receive expected credentials: %v", err)
	}
	output, err = call("other.example")
	if err == nil || bytes.Contains(output, []byte("test-login-token")) {
		t.Fatal("Git supplied the token to another host")
	}
}

func TestCredentialHelperRejectsMalformedInput(t *testing.T) {
	for _, host := range []string{"", "https://tf.registry.lan", "tf.registry.lan/path", "other@tf.registry.lan", "tf.registry.lan:0", "tf.registry.lan:65536", "TF.registry.lan"} {
		if err := serve("get", host, strings.NewReader(""), &bytes.Buffer{}, nil, "", "", "linux"); err == nil {
			t.Errorf("accepted invalid host %q", host)
		}
	}
	for _, request := range []string{
		"protocol=https\nprotocol=http\nhost=tf.registry.lan\n\n",
		"protocol=https\nhost=tf.registry.lan\nhost=other.example\n\n",
		"protocol=https\nhost=tf.registry.lan\nusername=token\nusername=other\n\n",
	} {
		var output bytes.Buffer
		if err := serve("get", "tf.registry.lan", strings.NewReader(request), &output, nil, "", "", "linux"); err == nil || output.Len() != 0 {
			t.Fatalf("accepted malformed input %q", request)
		}
	}
	for _, token := range []string{"unsafe\npassword=other", "unsafe\rvalue", "unsafe\x00value"} {
		var output bytes.Buffer
		if err := serve("get", "tf.registry.lan", strings.NewReader("protocol=https\nhost=tf.registry.lan\n\n"), &output,
			[]string{"TF_TOKEN_tf_registry_lan=" + token}, "", "", "linux"); err != nil || output.Len() != 0 {
			t.Fatal("returned an unsafe token")
		}
	}
}

func TestEnvironmentNamesAndWindowsCredentials(t *testing.T) {
	if token, found := environmentToken("my-registry.lan:8443", []string{
		"TF_TOKEN_my__registry_lan:8443=expected",
	}); !found || token != "expected" {
		t.Fatal("hyphen or port environment encoding was not recognized")
	}
	appData := t.TempDir()
	dir := filepath.Join(appData, "terraform.d")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials.tfrc.json"), []byte(`{"credentials":{"tf.registry.lan":{"token":"windows-token"}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := savedToken("tf.registry.lan", "", appData, "windows"); got != "windows-token" {
		t.Fatal("Windows Terraform login credentials were not found")
	}
}
