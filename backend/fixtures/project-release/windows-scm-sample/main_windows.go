//go:build windows

// A loopback-only HTTP fixture that can run under SCM or nt-app-runner.
package main

import (
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

type sample struct {
	listener net.Listener
	body     string
	slowStop bool
}

func (s sample) serve() {
	_ = http.Serve(s.listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, s.body) }))
}
func (s sample) Execute(_ []string, changes <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending}
	go s.serve()
	current := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	status <- current
	for cmd := range changes {
		switch cmd.Cmd {
		case svc.Interrogate:
			status <- current
		case svc.Stop, svc.Shutdown:
			status <- svc.Status{State: svc.StopPending}
			if s.slowStop {
				time.Sleep(13 * time.Second)
			}
			s.listener.Close()
			return false, 0
		}
	}
	return false, 0
}
func main() {
	if (len(os.Args) != 5 && len(os.Args) != 6) || os.Args[1] != "--fixture" {
		os.Exit(2)
	}
	port, e := strconv.Atoi(os.Args[3])
	if e != nil || port < 1024 || port > 65535 {
		os.Exit(2)
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:"+os.Args[3])
	if e != nil {
		os.Exit(1)
	}
	s := sample{listener: ln, body: os.Args[4]}
	if len(os.Args) == 6 {
		switch os.Args[5] {
		case "slow-stop":
			s.slowStop = true
		case "must-deny-write":
			exe, err := os.Executable()
			if err != nil {
				os.Exit(3)
			}
			// Merely request a write-only handle; never change the fixture.
			f, err := os.OpenFile(filepath.Join(filepath.Dir(exe), "version.txt"), os.O_WRONLY, 0)
			if err == nil {
				f.Close()
				os.Exit(3)
			}
			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				os.Exit(3)
			}
		default:
			os.Exit(2)
		}
	}
	inSCM, e := svc.IsWindowsService()
	if e != nil {
		os.Exit(1)
	}
	if os.Args[2] != "console" && inSCM {
		if e = svc.Run(os.Args[2], s); e != nil {
			os.Exit(1)
		}
		return
	}
	fmt.Println("fixture-output " + os.Args[4])
	s.serve()
}
