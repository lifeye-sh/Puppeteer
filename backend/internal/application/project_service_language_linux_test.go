//go:build linux

package application

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

type systemdPilotApplication struct {
	runtime, interpreter, entry string
	port                        int
	files                       map[string][]byte
}

func (a systemdPilotApplication) sortedCompanions() []string {
	var names []string
	for name := range a.files {
		if name != a.entry {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func TestProjectServiceLanguageTemplateNative(t *testing.T) {
	if os.Getenv("NT_PDR_TEMPLATE_SYSTEMD") != "1" {
		t.Skip("requires the disposable template systemd manager")
	}
	t.Setenv("NT_TEST_TRANSPORT", "https")
	for _, runtime := range []string{"nodejs", "dotnet"} {
		t.Run(runtime, func(t *testing.T) {
			interpreter := os.Getenv("NT_PDR_NODE_EXECUTABLE")
			if runtime == "dotnet" {
				interpreter = os.Getenv("NT_PDR_DOTNET_EXECUTABLE")
			}
			if interpreter == "" {
				t.Skip("runtime absent from pilot configuration")
			}
			if !filepath.IsAbs(interpreter) {
				t.Fatal("expected an absolute interpreter path")
			}
			probe, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			port := probe.Addr().(*net.TCPAddr).Port
			if e = probe.Close(); e != nil {
				t.Fatal(e)
			}
			marker := "template-probe-" + runtime
			app := systemdPilotApplication{runtime: runtime, interpreter: interpreter, port: port, files: map[string][]byte{}}
			if runtime == "nodejs" {
				app.entry = "server.cjs"
				app.files[app.entry] = []byte(fmt.Sprintf("require('node:http').createServer((req,res)=>{res.writeHead(req.url==='/health'?200:404);res.end(%q)}).listen(%d,'127.0.0.1');", marker, port))
			} else {
				app.entry = "Pilot.dll"
				dir := os.Getenv("NT_PDR_DOTNET_PILOT_DIR")
				if !filepath.IsAbs(dir) {
					t.Fatal("expected a directory with the published portable pilot")
				}
				for _, name := range []string{"Pilot.dll", "Pilot.deps.json", "Pilot.runtimeconfig.json"} {
					app.files[name], e = os.ReadFile(filepath.Join(dir, name))
					if e != nil {
						t.Fatal(e)
					}
				}
				app.files["version.txt"] = []byte(marker)
			}
			_, a, srv := r02Server(t, false)
			owner := loginAs(t, srv, "accept-admin")
			f := configuredServiceFixture(t, a, srv, owner, "template-"+runtime, false, false, &app)
			base := "/api/projects/" + f.Project
			r := call(t, srv.URL, "GET", base+"/units/"+f.Unit+"/runtime", nil, owner, origin)
			expect(t, r, 200)
			config := object(t, r)["config"].(map[string]any)
			service := config["deployment"].(map[string]any)["systemd"].(map[string]any)
			if config["reviewedTemplate"] == nil || service["group"] != f.Agent.ServiceUnits[0].Scope.Group {
				t.Fatal("reviewed template and registered group must match")
			}
			r = call(t, srv.URL, "POST", base+"/plans/"+f.Plan+"/service-runs", f.Input, owner, origin)
			expect(t, r, 200)
			id := object(t, r)["id"].(string)
			path := base + "/service-runs/" + id
			r = call(t, srv.URL, "POST", path+"/preflight", map[string]any{}, owner, origin)
			expect(t, r, 200)
			if object(t, r)["ready"] != true {
				t.Fatal("systemd preflight:", string(r.body))
			}
			expect(t, call(t, srv.URL, "POST", path+"/start", map[string]any{}, owner, origin), 204)
			r = call(t, srv.URL, "GET", path, nil, owner, origin)
			expect(t, r, 200)
			if object(t, r)["state"] != "succeeded" || object(t, r)["revision"] != float64(1) {
				t.Fatal("release did not succeed", object(t, r)["state"], object(t, r)["reason"])
			}
			client := http.Client{Timeout: 5 * time.Second}
			response, e := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
			if e != nil {
				t.Fatal(e)
			}
			defer response.Body.Close()
			body, e := io.ReadAll(io.LimitReader(response.Body, 4096))
			if e != nil || response.StatusCode != 200 || string(body) != marker {
				t.Fatalf("unexpected HTTP health result: status=%d matches=%t error=%v", response.StatusCode, string(body) == marker, e)
			}
			t.Logf("reviewed %s template; run=%s group=%s revision=1 HTTP=200 body=%s", runtime, id, service["group"], marker)
		})
	}
}
