//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/platform/winprivate"
)

var errWindowsEnrollmentUncertain = errors.New("Windows enrollment may have consumed its token; inspect and revoke the device/token in the control center before creating a new installation")

func windowsServiceEnroll(ctx context.Context, root, endpoint, name, tokenFile, caFile string) error {
	if !validAgentServiceRoot(root) || (tokenFile != "-" && !windowsProvisionPath(tokenFile)) {
		return errors.New("invalid Windows service root or token file path")
	}
	var raw []byte
	var err error
	if tokenFile == "-" {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 1025))
		if len(raw) > 1024 {
			clear(raw)
			return errors.New("registration input exceeds limit")
		}
	} else {
		raw, err = readPrivate(tokenFile)
	}
	if err != nil {
		return errors.New("private registration token unavailable")
	}
	defer clear(raw)
	token := strings.TrimSpace(string(raw))
	c := agent.Config{Endpoint: endpoint}
	if caFile != "" {
		if !windowsProvisionPath(caFile) {
			return errors.New("invalid private CA file path")
		}
		pem, e := (winprivate.MachineStore{}).Read(caFile)
		if e != nil || len(pem) == 0 || len(pem) > 12<<10 {
			return errors.New("private CA file unavailable or exceeds limit")
		}
		c.WindowsServiceCA = string(pem)
	}
	if err = validateWindowsEnrollment(c, name, token); err != nil {
		return err
	}
	client, err := c.Client()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	tree, err := openAgentInstallTree(root, true)
	if err != nil {
		return err
	}
	defer tree.Close()
	lock, err := tree.Lock(ctx, "installer.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = enrollWindowsIntoTree(ctx, tree, root, c, name, token, client); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]string{"state": "enrolled", "config": filepath.Join(root, "agent.json")})
}

func validateWindowsEnrollment(c agent.Config, name, token string) error {
	if name != strings.TrimSpace(name) || name == "" || len(name) > 200 || strings.ContainsAny(name, "\x00\r\n") {
		return errors.New("invalid Windows device name")
	}
	b, err := hex.DecodeString(token)
	if err != nil || len(b) != 32 {
		return errors.New("invalid registration token")
	}
	if c.AllowInsecureDevelopment || c.AgentID != "" || c.DeviceKey != "" || c.PendingKey != "" {
		return errors.New("invalid initial Windows configuration")
	}
	_, err = c.URL()
	return err
}

func enrollWindowsIntoTree(ctx context.Context, tree *winprivate.MachineTree, root string, c agent.Config, name, token string, client *http.Client) error {
	if err := validateWindowsEnrollment(c, name, token); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, filename := range []string{"agent.json", "installation.json", "enrollment.json"} {
		raw, err := tree.ReadFile(filename, winprivate.MaxBytes)
		clear(raw)
		if err == nil {
			return errWindowsEnrollmentUncertain
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	// Persist intent before sending a non-idempotent registration request. A
	// timeout/invalid response/write failure keeps it and never auto-resends.
	intent, _ := json.Marshal(struct {
		Endpoint, Name string
		StartedAt      time.Time
	}{c.Endpoint, name, time.Now().UTC()})
	if err := tree.CreateFile("enrollment.json", intent); err != nil {
		return err
	}
	raw, _ := json.Marshal(connectivity.Enrollment{RegistrationToken: token, Name: name, OS: "windows", Arch: runtime.GOARCH, Version: version})
	defer clear(raw)
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(c.Endpoint, "/")+"/api/agent/v1/enroll", bytes.NewReader(raw))
	if err != nil {
		return errWindowsEnrollmentUncertain
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return errWindowsEnrollmentUncertain
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return fmt.Errorf("%w (HTTP %d)", errWindowsEnrollmentUncertain, res.StatusCode)
	}
	response, err := io.ReadAll(io.LimitReader(res.Body, 16385))
	defer clear(response)
	if err != nil || len(response) > 16384 {
		return errWindowsEnrollmentUncertain
	}
	var enrolled connectivity.Enrolled
	decoder := json.NewDecoder(bytes.NewReader(response))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&enrolled) != nil || decoder.Decode(new(any)) != io.EOF || enrolled.ProtocolVersion != "nt-agent.v1" || enrolled.CredentialVersion != 1 {
		return errWindowsEnrollmentUncertain
	}
	c.AgentID, c.DeviceKey = enrolled.AgentID, enrolled.DeviceKey
	config, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return errWindowsEnrollmentUncertain
	}
	defer clear(config)
	if _, err = prepareWindowsConfig(ctx, filepath.Join(root, "agent.json"), config); err != nil {
		return errWindowsEnrollmentUncertain
	}
	if err = tree.CreateFile("agent.json", config); err != nil {
		return errWindowsEnrollmentUncertain
	}
	return nil
}
