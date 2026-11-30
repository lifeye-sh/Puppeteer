package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"puppeteer/backend/internal/agent"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/platform/buildmeta"
	"puppeteer/backend/internal/platform/projecthostprep"
	"puppeteer/backend/internal/platform/projectssh"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const version = buildmeta.Release

func main() {
	if e := run(); e != nil {
		log.Print(e)
		os.Exit(1)
	}
}
func run() error {
	showVersion := flag.Bool("version", false, "print the Agent release version and exit")
	endpoint := flag.String("endpoint", "", "HTTPS backend origin for enrollment")
	configPath := flag.String("config", "agent.json", "private device config file")
	tokenFile := flag.String("token-file", "", "private registration token file (first enrollment only)")
	name := flag.String("name", "", "device name")
	insecure := flag.Bool("allow-insecure-development", false, "allow HTTP only in isolated development")
	supervised := flag.Bool("supervise", false, "run managed Linux updater supervisor")
	healthFile := flag.String("health-file", "", "supervisor health acknowledgement")
	transportFile := flag.String("transport-config", "", "private initial transport settings for enrollment")
	initFileUnits := flag.Bool("init-file-units", false, "initialize explicitly configured private file deployment roots locally, then exit")
	initServiceUnits := flag.Bool("init-service-units", false, "initialize explicitly configured service deployment journals locally, then exit")
	provisionWindowsUnits := flag.Bool("provision-windows-units", false, "locally provision bound Windows units and pinned wrapper, then exit")
	wrapperFile := flag.String("wrapper-file", "", "local pinned nt-app-runner.exe distribution for Windows provisioning")
	windowsServiceAction := flag.String("windows-service", "", "Windows service: enroll, install, status, start, stop, uninstall or SCM-only run")
	windowsCAFile := flag.String("windows-ca-file", "", "machine-private CA PEM to pin for Windows service enrollment and subsequent connections")
	serviceRoot := flag.String("service-root", "", `private Windows service directory X:\NT-PDR-Agent`)
	sshPreflight := flag.Bool("ssh-preflight", false, "read-only Linux project preflight on standard input/output")
	hostDirectory := flag.String("init-host-preparation-directory", "", "locally create a new protected package-source and receipt directory for shared host preparation")
	flag.Parse()
	if *showVersion {
		if flag.NFlag() != 1 || flag.NArg() != 0 {
			return errors.New("--version must be used alone")
		}
		fmt.Println(version)
		return nil
	}
	if *hostDirectory != "" {
		if flag.NFlag() != 1 || flag.NArg() != 0 {
			return errors.New("host preparation directory initialization accepts only its local path")
		}
		return projecthostprep.InitDirectory(*hostDirectory)
	}
	if *sshPreflight {
		if runtime.GOOS != "linux" || flag.NFlag() != 1 || flag.NArg() != 0 {
			return errors.New("SSH preflight requires only --ssh-preflight on Linux")
		}
		return projectssh.Serve(context.Background(), os.Stdin, os.Stdout)
	}
	if *windowsServiceAction == "enroll" {
		invalid := false
		flag.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "windows-service", "service-root", "endpoint", "name", "token-file", "windows-ca-file":
			default:
				invalid = true
			}
		})
		if invalid || *serviceRoot == "" || *endpoint == "" || *name == "" || *tokenFile == "" || flag.NArg() != 0 {
			return errors.New("Windows enrollment requires only service-root, endpoint, name and a private token-file")
		}
		ctx, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		return windowsServiceEnroll(ctx, *serviceRoot, *endpoint, *name, *tokenFile, *windowsCAFile)
	}
	if *windowsCAFile != "" {
		return errors.New("--windows-ca-file requires Windows service enrollment")
	}
	if *windowsServiceAction != "" || *serviceRoot != "" {
		if *windowsServiceAction == "" || *serviceRoot == "" || *provisionWindowsUnits || *wrapperFile != "" || *tokenFile != "" || *transportFile != "" || *supervised || *initFileUnits || *initServiceUnits || *healthFile != "" || *endpoint != "" || *name != "" || *insecure || flag.NArg() != 0 {
			return errors.New("Windows service management requires only an action, service root and install config")
		}
		if *windowsServiceAction != "install" {
			invalid := false
			flag.Visit(func(f *flag.Flag) {
				if f.Name == "config" {
					invalid = true
				}
			})
			if invalid {
				return errors.New("installed Windows service uses only its machine-private config")
			}
		}
		ctx, done := context.WithTimeout(context.Background(), 45*time.Second)
		defer done()
		return windowsServiceCommand(ctx, *windowsServiceAction, *serviceRoot, *configPath)
	}
	if *provisionWindowsUnits || *wrapperFile != "" {
		if !*provisionWindowsUnits || *tokenFile != "" || *transportFile != "" || *supervised || *initFileUnits || *initServiceUnits || *healthFile != "" || *endpoint != "" || *name != "" || *insecure || flag.NArg() != 0 {
			return errors.New("Windows provisioning requires an existing machine config, plus a local distribution for wrapper units")
		}
		ctx, done := context.WithTimeout(context.Background(), 2*time.Minute)
		defer done()
		return provisionWindowsFromFiles(ctx, *configPath, *wrapperFile)
	}
	if (*initFileUnits || *initServiceUnits) && (*tokenFile != "" || *supervised || *transportFile != "" || *initFileUnits && *initServiceUnits) {
		return errors.New("file unit initialization requires an existing private config and cannot enroll or supervise")
	}
	if runtime.GOOS == "windows" {
		return errors.New("Windows requires the explicit --windows-service command and a machine-private installation")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var c agent.Config
	if *transportFile != "" {
		raw, e := readPrivate(*transportFile)
		if e != nil {
			return e
		}
		if json.Unmarshal(raw, &c) != nil || c.DeviceKey != "" {
			return errors.New("invalid enrollment transport settings")
		}
	}
	if *tokenFile != "" {
		if _, e := os.Stat(*configPath); !os.IsNotExist(e) {
			return errors.New("config exists or cannot be checked; refusing enrollment")
		}
		if *endpoint != "" {
			c.Endpoint = *endpoint
		}
		c.AllowInsecureDevelopment = c.AllowInsecureDevelopment || *insecure
		if _, e := c.URL(); e != nil {
			return e
		}
		raw, e := readPrivate(*tokenFile)
		if e != nil {
			return e
		}
		token := strings.TrimSpace(string(raw))
		if len(token) != 64 {
			return errors.New("invalid token file")
		}
		if *name == "" {
			return errors.New("device name required")
		}
		body, _ := json.Marshal(connectivity.Enrollment{RegistrationToken: token, Name: *name, OS: runtime.GOOS, Arch: runtime.GOARCH, Version: version})
		enrollCtx, done := context.WithTimeout(ctx, 15*time.Second)
		defer done()
		req, _ := http.NewRequestWithContext(enrollCtx, "POST", strings.TrimRight(c.Endpoint, "/")+"/api/agent/v1/enroll", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		client, e := c.Client()
		if e != nil {
			return e
		}
		res, e := client.Do(req)
		if e != nil {
			return errors.New("registration request failed; check token status before retry")
		}
		defer res.Body.Close()
		if res.StatusCode != 201 {
			return fmt.Errorf("registration rejected (HTTP %d)", res.StatusCode)
		}
		var enrolled connectivity.Enrolled
		if e = json.NewDecoder(io.LimitReader(res.Body, 16384)).Decode(&enrolled); e != nil {
			return errors.New("invalid registration response; create a new token")
		}
		if len(enrolled.DeviceKey) != 64 || enrolled.AgentID == "" {
			return errors.New("invalid enrollment identity")
		}
		c.AgentID = enrolled.AgentID
		c.DeviceKey = enrolled.DeviceKey
		b, _ := json.MarshalIndent(c, "", "  ")
		if e = createPrivate(*configPath, b); e != nil {
			return errors.New("cannot save private config; revoke device and enroll again")
		}
		log.Print("device registered; private configuration saved")
	} else {
		raw, e := readPrivate(*configPath)
		if e != nil {
			return e
		}
		if e = json.Unmarshal(raw, &c); e != nil {
			return errors.New("invalid config")
		}
		if _, e = c.URL(); e != nil {
			return e
		}
	}
	if *initFileUnits {
		return agent.InitFileUnits(ctx, c)
	}
	if *initServiceUnits {
		return agent.InitServiceUnits(ctx, c)
	}
	if *supervised {
		return supervise(ctx, c, *configPath)
	}
	return runAgent(ctx, c, *configPath, *healthFile)
}
