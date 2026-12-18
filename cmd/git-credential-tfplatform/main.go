package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var hostnamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)

func main() {
	flags := flag.NewFlagSet("git-credential-tfplatform", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	host := flags.String("host", "", "")
	if flags.Parse(os.Args[1:]) != nil || flags.NArg() != 1 {
		os.Exit(1)
	}
	home, _ := os.UserHomeDir()
	if err := serve(flags.Arg(0), *host, os.Stdin, os.Stdout, os.Environ(), home, os.Getenv("APPDATA"), runtime.GOOS); err != nil {
		os.Exit(1)
	}
}

func validHost(host string) bool {
	if host == "" || host != strings.ToLower(host) || strings.ContainsAny(host, "/\\@?# \t\r\n") {
		return false
	}
	name := host
	if strings.Contains(host, ":") {
		var port string
		var err error
		name, port, err = net.SplitHostPort(host)
		if err != nil {
			return false
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return false
		}
	}
	return hostnamePattern.MatchString(name) && !strings.Contains(name, "..")
}

func serve(action, host string, input io.Reader, output io.Writer, environ []string, home, appData, goos string) error {
	if !validHost(host) {
		return fmt.Errorf("invalid registry host")
	}
	if action == "store" || action == "erase" {
		return nil
	}
	if action != "get" {
		return fmt.Errorf("unsupported action")
	}
	values := make(map[string]string)
	scanner := bufio.NewScanner(io.LimitReader(input, 16<<10))
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("invalid Git credential request")
		}
		if key == "protocol" || key == "host" || key == "username" {
			if _, exists := values[key]; exists {
				return fmt.Errorf("duplicate Git credential attribute")
			}
			values[key] = value
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if values["protocol"] != "https" || !strings.EqualFold(values["host"], host) ||
		(values["username"] != "" && values["username"] != "token") {
		return nil
	}
	token, found := environmentToken(host, environ)
	if !found {
		token = savedToken(host, home, appData, goos)
	}
	if token == "" || len(token) > 1024 || strings.ContainsAny(token, "\r\n\x00") {
		return nil
	}
	_, err := fmt.Fprintf(output, "username=token\npassword=%s\n\n", token)
	return err
}

func environmentToken(host string, environ []string) (string, bool) {
	var token string
	var found bool
	for _, entry := range environ {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(name, "TF_TOKEN_") {
			continue
		}
		encoded := strings.TrimPrefix(name, "TF_TOKEN_")
		decoded := strings.ReplaceAll(strings.ReplaceAll(encoded, "__", "-"), "_", ".")
		if strings.EqualFold(decoded, host) {
			token, found = value, true
		}
	}
	return token, found
}

func savedToken(host, home, appData, goos string) string {
	var directory string
	if goos == "windows" {
		if appData == "" {
			return ""
		}
		directory = filepath.Join(appData, "terraform.d")
	} else {
		if home == "" {
			return ""
		}
		directory = filepath.Join(home, ".terraform.d")
	}
	file, err := os.Open(filepath.Join(directory, "credentials.tfrc.json"))
	if err != nil {
		return ""
	}
	defer file.Close()
	var data struct {
		Credentials map[string]struct {
			Token string `json:"token"`
		} `json:"credentials"`
	}
	if json.NewDecoder(io.LimitReader(file, 1<<20)).Decode(&data) != nil {
		return ""
	}
	var token string
	found := false
	for key, credential := range data.Credentials {
		if strings.EqualFold(key, host) {
			if found {
				return ""
			}
			token, found = credential.Token, true
		}
	}
	return token
}
