package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"puppeteer/backend/internal/platform/projecttaskoutput"
)

type localBinding struct {
	ID               string
	Token            string
	Owner            string
	Server           string
	DefinitionSHA256 string
	ExecutableSHA256 string
	OutputDirectory  string
}

func exactJSON(raw []byte, out any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e := d.Decode(out); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return errors.New("unexpected trailing JSON")
	}
	return nil
}
func readBoundedFile(path string, limit int64) ([]byte, error) {
	f, err := openDefinition(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("expected a bounded regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(raw)) > limit {
		return nil, errors.New("file exceeds allowed size")
	}
	return raw, err
}

func pinnedExecutable(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("expected an installed regular executable")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func validServer(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || u.RawPath != "" {
		return false
	}
	return u.Scheme == "https" || (u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))
}

func bindingEnroll(ctx context.Context, args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("enroll", flag.ContinueOnError)
	f.SetOutput(out)
	packetPath := f.String("packet", "", "binding packet downloaded from the plan")
	state := f.String("state", "", "new private local binding file")
	server := f.String("server", "", "trusted HTTPS origin of the release center")
	resultDir := f.String("out-dir", "", "existing absolute directory for task archives")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if *packetPath == "" || !filepath.IsAbs(*state) || !validServer(*server) || !filepath.IsAbs(*resultDir) || f.NArg() < 1 {
		return 2, errors.New("specify -packet, absolute -state, trusted -server, absolute -out-dir and -- program [arguments]")
	}
	raw, err := readBoundedFile(*packetPath, 2<<20)
	if err != nil {
		return 2, err
	}
	var packet projecttaskoutput.BindingPacket
	if err = exactJSON(raw, &packet); err != nil {
		return 2, err
	}
	id, err := uuid.Parse(packet.ID)
	if err != nil || id == uuid.Nil || id.String() != packet.ID {
		return 2, errors.New("invalid binding ID")
	}
	key, err := hex.DecodeString(packet.Token)
	if err != nil || len(key) != 32 || !slices.Contains([]string{"manual", "system", "platform"}, packet.Owner) {
		return 2, errors.New("invalid binding packet")
	}
	var definition projecttaskoutput.Definition
	if err = exactJSON(packet.Definition, &definition); err != nil {
		return 2, err
	}
	if definition.Process.Executable != f.Arg(0) || !slices.Equal(definition.Process.Arguments, f.Args()[1:]) {
		return 2, errors.New("local command and arguments must match the frozen definition")
	}
	dir, err := filepath.Abs(*resultDir)
	if err != nil {
		return 2, err
	}
	if stat, err := os.Stat(dir); err != nil || !stat.IsDir() {
		return 2, errors.New("output directory must already exist")
	}
	for _, path := range []string{dir, filepath.Dir(*state)} {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return 2, err
		}
		work, err := filepath.EvalSymlinks(definition.Process.WorkingDirectory)
		if err != nil {
			return 2, err
		}
		rel, err := filepath.Rel(work, real)
		if err != nil || rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return 2, errors.New("store binding and archives outside the task working directory")
		}
	}
	canonical, err := json.Marshal(definition)
	if err != nil {
		return 2, err
	}
	dPath := *state + ".definition.json"
	if err = writeEnrolledDefinition(dPath, canonical); err != nil {
		return 2, err
	}
	d, err := loadDefinition(dPath)
	if err != nil {
		return 2, err
	}
	executable, err := pinnedExecutable(d.Process.Executable)
	if err != nil {
		return 2, err
	}
	b := localBinding{packet.ID, packet.Token, packet.Owner, *server, d.fileSHA256, executable, dir}
	data, err := json.Marshal(b)
	if err != nil {
		return 2, err
	}
	if err = createBindingState(*state, data); err != nil {
		previous, readErr := readBindingState(*state)
		if readErr != nil || !bytes.Equal(previous, data) {
			return 2, err
		}
	}
	if _, err = b.poll(ctx, d, "register"); err != nil {
		return 2, fmt.Errorf("binding saved; repeat enroll after reconnecting: %w", err)
	}
	fmt.Fprintln(out, "registered", b.ID)
	return 0, nil
}

func loadBinding(state string) (localBinding, loadedDefinition, error) {
	var b localBinding
	var d loadedDefinition
	if !filepath.IsAbs(state) {
		return b, d, errors.New("absolute binding state path required")
	}
	raw, err := readBindingState(state)
	if err != nil {
		return b, d, err
	}
	if err = exactJSON(raw, &b); err != nil {
		return b, d, err
	}
	if !validServer(b.Server) {
		return b, d, errors.New("invalid binding origin")
	}
	d, err = loadDefinition(state + ".definition.json")
	if err != nil {
		return b, d, err
	}
	if d.fileSHA256 != b.DefinitionSHA256 {
		return b, d, errors.New("local definition digest changed; register a new binding")
	}
	return b, d, nil
}
func (b localBinding) request(ctx context.Context, path, contentType string, body io.Reader) ([]byte, error) {
	client := http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, "POST", b.Server+"/api/project-task-bindings/"+b.ID+"/"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+b.Token)
	req.Header.Set("Content-Type", contentType)
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("task binding %s returned HTTP %d", path, res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if len(raw) > 4096 {
		return nil, errors.New("oversize binding response")
	}
	return raw, err
}
func (b localBinding) poll(ctx context.Context, d loadedDefinition, mode string) (projecttaskoutput.Assignment, error) {
	var out projecttaskoutput.Assignment
	input := projecttaskoutput.Poll{Mode: mode, PlanID: d.PlanID, SnapshotSHA256: d.SnapshotSHA256, DefinitionSHA256: d.fileSHA256}
	raw, _ := json.Marshal(input)
	body, err := b.request(ctx, "poll", "application/json", bytes.NewReader(raw))
	if err != nil {
		return out, err
	}
	if err = exactJSON(body, &out); err != nil {
		return out, err
	}
	switch out.Action {
	case "idle":
		if out.RunID == "" {
			return out, nil
		}
	case "run", "upload":
		id, e := uuid.Parse(out.RunID)
		if e == nil && id != uuid.Nil && id.String() == out.RunID {
			return out, nil
		}
	}
	return out, errors.New("unsupported task assignment")
}

func bindingTick(ctx context.Context, args []string, out io.Writer) (int, error) {
	f := flag.NewFlagSet("tick", flag.ContinueOnError)
	f.SetOutput(out)
	state := f.String("state", "", "absolute private binding file")
	if err := f.Parse(args); err != nil {
		return 2, err
	}
	if f.NArg() != 0 {
		return 2, errors.New("tick accepts only a locally registered state")
	}
	b, d, err := loadBinding(*state)
	if err != nil {
		return 2, err
	}
	d.executableSHA256 = b.ExecutableSHA256
	assignment, err := b.poll(ctx, d, "tick")
	if err != nil {
		return 2, err
	}
	if assignment.Action == "idle" {
		return 0, nil
	}
	archive := filepath.Join(b.OutputDirectory, assignment.RunID+".zip")
	if assignment.Action == "run" {
		if err = os.Chdir(d.Process.WorkingDirectory); err != nil {
			return 2, err
		}
		_, err = executeLocalTask(ctx, d, archive, assignment.RunID, out)
		if err != nil {
			return 2, err
		}
	}
	data, err := readBoundedFile(archive, projecttaskoutput.MaxArchiveBytes)
	if errors.Is(err, os.ErrNotExist) && assignment.Action == "upload" {
		fmt.Fprintln(out, "awaiting local result", assignment.RunID)
		return 0, nil
	}
	if err != nil {
		return 2, err
	}
	if _, err = b.request(ctx, "result", "application/zip", bytes.NewReader(data)); err != nil {
		return 2, err
	}
	fmt.Fprintln(out, "archived", assignment.RunID)
	return 0, nil
}

func writeEnrolledDefinition(dPath string, canonical []byte) error {
	file, err := os.OpenFile(dPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		old, readErr := readBoundedFile(dPath, 1<<20)
		if readErr == nil && bytes.Equal(old, canonical) {
			return nil
		}
		return errors.New("local definition already exists with different content")
	}
	if err != nil {
		return err
	}
	_, err = file.Write(canonical)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return nil
}
