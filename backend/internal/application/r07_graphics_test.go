package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/gorilla/websocket"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"puppeteer/backend/internal/platform/guac"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestR07GraphicsAuditReadonlyAndTermination(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { testGraphicsAuditReadonlyAndTermination(t, false, false) })
	t.Run("raw", func(t *testing.T) { testGraphicsAuditReadonlyAndTermination(t, true, false) })
}

func testGraphicsAuditReadonlyAndTermination(t *testing.T, rawTransport bool, legacyRDP bool, names ...string) {
	qualityName := ""
	if len(names) > 0 {
		qualityName = names[0]
	}
	quality, _ := guac.DisplayQuality(qualityName)
	expectedWidth, expectedHeight := "1280", "720"
	query := url.Values{"graphicsTransport": {"raw"}, "graphicsDiagnostics": {"1"}, "graphicsQuality": {qualityName}}
	if qualityName != "" {
		query.Set("graphicsWidth", "1600")
		query.Set("graphicsHeight", "900")
		if qualityName != "economy" {
			expectedWidth, expectedHeight = "1600", "900"
		}
	}
	attach := func(t *testing.T, srv *httptest.Server, c *http.Cookie, id, ticket string) *websocket.Conn {
		if !rawTransport {
			return attach(t, srv, c, id, ticket)
		}
		h := http.Header{"Origin": []string{origin}, "Cookie": []string{c.String()}}
		ws, _, e := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/sessions/"+id+"/ws?"+query.Encode(), h)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { ws.Close() })
		if e = ws.WriteMessage(websocket.TextMessage, []byte("3"+ticket)); e != nil {
			t.Fatal(e)
		}
		return ws
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	target, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer target.Close()
	go func() {
		for {
			c, e := target.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				io.Copy(c, c)
			}()
		}
	}()
	daemon, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer daemon.Close()
	var forwardedSizes atomic.Int32
	var replacementSize atomic.Bool
	syncedAfterResize := make(chan struct{}, 1)
	var inputs atomic.Int32
	var keepalives atomic.Int32
	go func() {
		for {
			c, e := daemon.Accept()
			if e != nil {
				return
			}
			go func() {
				defer c.Close()
				stop := context.AfterFunc(ctx, func() { c.Close() })
				defer stop()
				reader := guac.NewReader(c)
				if _, e := reader.Read(); e != nil {
					return
				}
				io.WriteString(c, guac.Encode("args", "VERSION_1_1_0", "hostname", "port", "password", "read-only", "security", "ignore-cert", "color-depth", "enable-font-smoothing", "resize-method", "width", "height"))
				size, e := reader.Read()
				wantWidth, wantHeight := expectedWidth, expectedHeight
				if replacementSize.Load() {
					wantWidth, wantHeight = "1120", "760"
				}
				if e != nil || len(size) != 4 || size[0] != "size" || size[1] != wantWidth || size[2] != wantHeight || size[3] != "96" {
					t.Error("incorrect initial display size", size)
					return
				}
				for i := 0; i < 3; i++ {
					if _, e := reader.Read(); e != nil {
						return
					}
				}
				p, e := reader.Read()
				if e != nil || len(p) != 13 {
					return
				}
				if legacyRDP && (p[6] != "rdp" || p[7] != "false" || p[8] != strconv.Itoa(quality.Depth) || p[9] != strconv.FormatBool(quality.Smooth)) {
					return
				}
				if legacyRDP && (p[10] != "" || p[11] != wantWidth || p[12] != wantHeight) {
					t.Error("incorrect RDP display parameters", p[10:])
					return
				}
				remote, e := net.Dial("tcp", net.JoinHostPort(p[2], p[3]))
				if e != nil {
					return
				}
				defer remote.Close()
				io.WriteString(remote, "route")
				buf := make([]byte, 5)
				if _, e = io.ReadFull(remote, buf); e != nil || string(buf) != "route" {
					return
				}
				io.WriteString(c, guac.Encode("ready", "fixture")+guac.Encode("size", "0", "640", "360")+guac.Encode("sync", "42"))
				for {
					p, e := reader.Read()
					if e != nil {
						return
					}
					if p[0] == "size" {
						forwardedSizes.Add(1)
					}
					if len(p) == 2 && p[0] == "sync" && p[1] == "47" {
						syncedAfterResize <- struct{}{}
					}
					if len(p) == 2 && p[0] == "sync" {
						switch p[1] {
						case "51": // Gateway transport interrupted without an end instruction.
							return
						case "52":
							io.WriteString(c, guac.Encode("disconnect"))
							return
						case "53":
							io.WriteString(c, guac.Encode("error", "Session expired", "522"))
							return
						case "54":
							io.WriteString(c, guac.Encode("error", "Upstream timeout", "514"))
							return
						}
					}
					if p[0] == "key" {
						inputs.Add(1)
					}
					if p[0] == "nop" {
						keepalives.Add(1)
					}
					io.WriteString(c, guac.Encode("sync", "43"))
				}
			}()
		}
	}()
	_, a, srv := r02Server(t, false)
	a.config.GuacdAddr = daemon.Addr().String()
	a.config.GuacdRelayHost = "127.0.0.1"
	admin := loginAs(t, srv, "accept-admin")
	credential := postID(t, srv, "/api/admin/credentials", credInput("graphics credential"), admin)
	body := assetInput("R07 VNC", credential, "")
	body["protocol"] = "vnc"
	if legacyRDP {
		body["protocol"] = "rdp"
		body["rdpSecurity"] = "rdp"
	}
	body["host"] = "127.0.0.1"
	body["port"] = target.Addr().(*net.TCPAddr).Port
	asset := postID(t, srv, "/api/admin/assets", body, admin)
	stages := map[string]string{}
	readFrame := func(ws *websocket.Conn) {
		t.Helper()
		ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			_, b, e := ws.ReadMessage()
			if e != nil {
				t.Fatal(e)
			}
			if len(b) > 0 && b[0] == 'P' {
				var progress struct {
					Stage, Label, Status string
					ElapsedMS            int64
				}
				if err := json.Unmarshal(b[1:], &progress); err != nil || progress.ElapsedMS < 0 {
					t.Fatal("invalid progress", err)
				}
				stages[progress.Stage] = progress.Status
				if strings.Contains(string(b), "password") {
					t.Fatal("diagnostic secret")
				}
			}
			if len(b) > 0 && ((!rawTransport && b[0] == '7') || (rawTransport && b[0] == 'G')) {
				return
			}
		}
	}
	send := func(ws *websocket.Conn, p ...string) {
		t.Helper()
		data := "7" + base64.StdEncoding.EncodeToString([]byte(guac.Encode(p...)))
		if rawTransport {
			data = "G" + guac.Encode(p...)
		}
		if e := ws.WriteMessage(websocket.TextMessage, []byte(data)); e != nil {
			t.Fatal(e)
		}
	}
	checkReconnect := func(id, want string) {
		t.Helper()
		detail := object(t, call(t, srv.URL, "GET", "/api/sessions/"+id, nil, admin, origin))
		if got := detail["rdpReconnect"]; got != want {
			t.Fatalf("session %s reconnect = %v, want %s", id, got, want)
		}
	}
	checkCloseCode := func(ws *websocket.Conn, want int) {
		t.Helper()
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		for {
			_, _, err := ws.ReadMessage()
			if err != nil {
				if !websocket.IsCloseError(err, want) {
					t.Fatalf("close = %v, want %d", err, want)
				}
				return
			}
		}
	}
	id, ticket := reserve(t, srv, admin, asset, false)
	ws := attach(t, srv, admin, id, ticket)
	readFrame(ws)
	if rawTransport {
		for _, name := range []string{"control", "target", "credential", "handshake"} {
			if stages[name] != "succeeded" {
				t.Fatal("missing stage", name, stages)
			}
		}
	}
	if legacyRDP {
		// Previously deployed browsers send size changes. A following sync must
		// still reach the gateway on the same connection.
		send(ws, "size", "1280", "800")
		send(ws, "sync", "47")
		select {
		case <-syncedAfterResize:
		case <-time.After(5 * time.Second):
			t.Fatal("gateway did not receive sync after viewport change")
		}
		readFrame(ws)
		if forwardedSizes.Load() != 0 {
			t.Fatal("RDP size was forwarded after negotiation")
		}
	}
	if _, e = a.db.Exec(ctx, `UPDATE sessions SET last_activity_at=clock_timestamp()-interval '5 minutes' WHERE id=$1`, id); e != nil {
		t.Fatal(e)
	}
	// A stalled downstream frame must not block browser liveness reaching guacd.
	a.liveMu.Lock()
	live := a.live[id]
	a.liveMu.Unlock()
	func() {
		live.writeMu.Lock()
		defer live.writeMu.Unlock()
		if e := ws.WriteMessage(websocket.TextMessage, []byte("9heartbeat")); e != nil {
			t.Fatal(e)
		}
		for deadline := time.Now().Add(2 * time.Second); keepalives.Load() == 0 && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
		if keepalives.Load() != 1 {
			t.Fatal("browser heartbeat blocked behind display output or not forwarded to guacd")
		}
	}()
	send(ws, "sync", "42")
	readFrame(ws)
	var oldActivity bool
	if e = a.db.Row(ctx, `SELECT last_activity_at<clock_timestamp()-interval '4 minutes' FROM sessions WHERE id=$1`, id).Scan(&oldActivity); e != nil || !oldActivity {
		t.Fatal("graphics sync extended activity", e)
	}
	send(ws, "key", "65", "1")
	for deadline := time.Now().Add(time.Second); inputs.Load() == 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if inputs.Load() != 1 {
		t.Fatal("key not delivered")
	}
	if e = a.db.Row(ctx, `SELECT last_activity_at>clock_timestamp()-interval '2 seconds' FROM sessions WHERE id=$1`, id).Scan(&oldActivity); e != nil || !oldActivity {
		t.Fatal("graphics key did not refresh activity", e)
	}
	ws.Close()
	waitClosed(t, a, id)
	if legacyRDP {
		checkReconnect(id, "retry")
	}
	result := call(t, srv.URL, "GET", "/api/sessions/"+id+"/recording", nil, admin, "")
	expect(t, result, 200)
	if !strings.Contains(string(result.body), "guacamole-events-v1") || strings.Contains(string(result.body), "password") {
		t.Fatal("recording format/secret")
	}
	for _, input := range [][]string{{"key", "65", "1"}, {"clipboard", "1", "text/plain"}, {"size", "800", "600"}} {
		id, ticket = reserve(t, srv, admin, asset, true)
		ws = attach(t, srv, admin, id, ticket)
		readFrame(ws)
		send(ws, input...)
		waitClosed(t, a, id)
		ws.Close()
		if inputs.Load() != 1 {
			t.Fatal("readonly bypass")
		}
	}
	id, ticket = reserve(t, srv, admin, asset, false)
	ws = attach(t, srv, admin, id, ticket)
	readFrame(ws)
	expect(t, call(t, srv.URL, "POST", "/api/sessions/"+id+"/terminate", nil, admin, origin), 204)
	if legacyRDP {
		checkCloseCode(ws, websocket.CloseNormalClosure)
		checkReconnect(id, "stop")
	}
	waitClosed(t, a, id)
	ws.Close()
	// Audit quota failure must stop the live transport before forwarding more display data.
	id, ticket = reserve(t, srv, admin, asset, false)
	ws = attach(t, srv, admin, id, ticket)
	readFrame(ws)
	_, e = a.db.Exec(ctx, `UPDATE recordings SET bytes=67108864 WHERE session_id=$1`, id)
	if e != nil {
		t.Fatal(e)
	}
	send(ws, "sync", "42")
	waitClosed(t, a, id)
	ws.Close()
	s, e := a.sessions.Get(ctx, id)
	if e != nil || s.State != "interrupted" {
		t.Fatal("recording failure did not interrupt", s.State, e)
	}
	if legacyRDP && qualityName == "" {
		checkReconnect(id, "stop")
		id, ticket = reserve(t, srv, admin, asset, true)
		ws = attach(t, srv, admin, id, ticket)
		readFrame(ws)
		checkReconnect(id, "wait")
		if e := ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "resize"), time.Now().Add(time.Second)); e != nil {
			t.Fatal(e)
		}
		if reason := waitClosed(t, a, id); reason != "viewport_resized" {
			t.Fatalf("resize ended as %s", reason)
		}
		checkReconnect(id, "retry")
		ws.Close()
		previous := id
		if _, err := a.db.Exec(ctx, `UPDATE sessions SET last_activity_at=clock_timestamp()-interval '30 seconds' WHERE id=$1`, previous); err != nil {
			t.Fatal(err)
		}
		replacementSize.Store(true)
		query.Set("graphicsWidth", "1120")
		query.Set("graphicsHeight", "760")
		query.Set("graphicsPreviousSession", previous)
		for _, tc := range []struct {
			sync, verdict string
			code          int
		}{
			{"51", "retry", websocket.CloseTryAgainLater},
			{"52", "stop", websocket.CloseNormalClosure},
			{"53", "stop", websocket.CloseNormalClosure},
			{"54", "retry", websocket.CloseTryAgainLater},
		} {
			id, ticket = reserve(t, srv, admin, asset, true)
			ws = attach(t, srv, admin, id, ticket)
			readFrame(ws)
			var inherited bool
			if err := a.db.Row(ctx, `SELECT a.last_activity_at=b.last_activity_at FROM sessions a,sessions b WHERE a.id=$1 AND b.id=$2`, id, previous).Scan(&inherited); err != nil || !inherited {
				t.Fatal("replacement reset the input deadline", err)
			}
			send(ws, "sync", tc.sync)
			checkCloseCode(ws, tc.code)
			waitClosed(t, a, id)
			checkReconnect(id, tc.verdict)
			ws.Close()
		}
		if _, err := a.db.Exec(ctx, `UPDATE sessions SET last_activity_at=clock_timestamp()-interval '24 hours' WHERE id=$1`, previous); err != nil {
			t.Fatal(err)
		}
		id, ticket = reserve(t, srv, admin, asset, true)
		ws = attach(t, srv, admin, id, ticket)
		checkCloseCode(ws, websocket.CloseNormalClosure)
		if reason := waitClosed(t, a, id); reason != "idle_timeout" {
			t.Fatalf("idle predecessor restored: %s", reason)
		}
		checkReconnect(id, "stop")
		ws.Close()
		id, ticket = reserve(t, srv, admin, asset, false)
		ws = attach(t, srv, admin, id, ticket)
		checkCloseCode(ws, websocket.CloseNormalClosure)
		if reason := waitClosed(t, a, id); reason != "invalid_predecessor" {
			t.Fatalf("read-only predecessor restored with write access: %s", reason)
		}
		checkReconnect(id, "stop")
		ws.Close()
		query.Del("graphicsPreviousSession")
	}
	if os.Getenv("NT_R17_GRAPHICS_LOAD") == "1" {
		ids := make([]string, 4)
		clients := make([]*websocket.Conn, 4)
		for i := range ids {
			sid, ticket := reserve(t, srv, admin, asset, false)
			ids[i] = sid
			clients[i] = attach(t, srv, admin, sid, ticket)
			readFrame(clients[i])
		}
		start := time.Now()
		frames := 0
		for time.Since(start) < time.Minute {
			for _, client := range clients {
				send(client, "key", "65", "1")
				readFrame(client)
				frames++
			}
			time.Sleep(time.Second)
		}
		for i, client := range clients {
			client.Close()
			waitClosed(t, a, ids[i])
			expect(t, call(t, srv.URL, "GET", "/api/sessions/"+ids[i]+"/recording", nil, admin, origin), 200)
		}
		t.Logf("graphics simulated capacity: concurrent=4 input/response rounds=%d elapsed=%s", frames, time.Since(start))
	}
}

func TestInitialRDPSize(t *testing.T) {
	for _, tt := range []struct {
		name, quality, query string
		width, height        int
		ok                   bool
	}{
		{"old client", "", "", 1280, 720, true},
		{"quality fallback", "balanced", "", 1920, 1080, true},
		{"small viewport", "balanced", "graphicsWidth=813&graphicsHeight=601", 812, 600, true},
		{"large viewport", "economy", "graphicsWidth=2560&graphicsHeight=1440", 1280, 720, true},
		{"missing height", "balanced", "graphicsWidth=800", 0, 0, false},
		{"duplicate width", "balanced", "graphicsWidth=800&graphicsWidth=900&graphicsHeight=600", 0, 0, false},
		{"empty size", "balanced", "graphicsWidth=&graphicsHeight=", 0, 0, false},
		{"small height", "sharp", "graphicsWidth=800&graphicsHeight=1", 0, 0, false},
		{"oversized width", "sharp", "graphicsWidth=8193&graphicsHeight=600", 0, 0, false},
		{"noninteger", "balanced", "graphicsWidth=12.5&graphicsHeight=600", 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			quality, _ := guac.DisplayQuality(tt.quality)
			query, err := url.ParseQuery(tt.query)
			if err != nil {
				t.Fatal(err)
			}
			w, h, ok := initialRDPSize(query, quality)
			if w != tt.width || h != tt.height || ok != tt.ok {
				t.Fatalf("got (%d, %d, %t), want (%d, %d, %t)", w, h, ok, tt.width, tt.height, tt.ok)
			}
		})
	}
}

func TestR07LegacyRDPAuditReadonlyAndTermination(t *testing.T) {
	testGraphicsAuditReadonlyAndTermination(t, true, true)
}

func TestR07QualityAuditReadonlyAndTermination(t *testing.T) {
	for _, name := range []string{"economy", "balanced", "sharp"} {
		t.Run(name, func(t *testing.T) { testGraphicsAuditReadonlyAndTermination(t, true, true, name) })
	}
}

func TestR07TargetFailureDiagnostic(t *testing.T) {
	for _, protocol := range []string{"vnc", "rdp"} {
		t.Run(protocol, func(t *testing.T) { testTargetFailureDiagnostic(t, protocol) })
	}
}

func testTargetFailureDiagnostic(t *testing.T, protocol string) {
	_, a, srv := r02Server(t, false)
	daemon, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer daemon.Close()
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := closed.Addr().(*net.TCPAddr).Port
	closed.Close()
	go func() {
		conn, e := daemon.Accept()
		if e == nil {
			defer conn.Close()
			io.Copy(io.Discard, conn)
		}
	}()
	a.config.GuacdAddr = daemon.Addr().String()
	a.config.GuacdRelayHost = "127.0.0.1"
	admin := loginAs(t, srv, "accept-admin")
	credential := postID(t, srv, "/api/admin/credentials", credInput("failure credential"), admin)
	body := assetInput("unreachable graphics", credential, "")
	body["protocol"] = protocol
	if protocol == "rdp" {
		body["rdpSecurity"] = "rdp"
	}
	body["host"] = "127.0.0.1"
	body["port"] = port
	asset := postID(t, srv, "/api/admin/assets", body, admin)
	id, ticket := reserve(t, srv, admin, asset, false)
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/api/sessions/"+id+"/ws?graphicsTransport=raw&graphicsDiagnostics=1", http.Header{"Origin": []string{origin}, "Cookie": []string{admin.String()}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	ws.WriteMessage(websocket.TextMessage, []byte("3"+ticket))
	stages := map[string]string{}
	for {
		_, data, err := ws.ReadMessage()
		if err != nil {
			t.Fatal(err)
		}
		if len(data) == 0 {
			continue
		}
		if data[0] == 'P' {
			var v struct{ Stage, Status string }
			if json.Unmarshal(data[1:], &v) != nil {
				t.Fatal("invalid diagnostic")
			}
			stages[v.Stage] = v.Status
		}
		if data[0] == '0' {
			break
		}
	}
	if stages["control"] != "succeeded" || stages["target"] != "failed" || stages["handshake"] != "" {
		t.Fatal(stages)
	}
	waitClosed(t, a, id)
	access, err := a.audit.Access(context.Background(), id)
	if err != nil || access.Reason != "graphics_target_unavailable" {
		t.Fatal(access.Reason, err)
	}
	if protocol == "rdp" {
		_, _, err := ws.ReadMessage()
		if !websocket.IsCloseError(err, websocket.CloseTryAgainLater) {
			t.Fatalf("transient target failure close = %v", err)
		}
		detail := object(t, call(t, srv.URL, "GET", "/api/sessions/"+id, nil, admin, origin))
		if detail["rdpReconnect"] != "retry" {
			t.Fatal("temporary target failure stopped recovery", detail["rdpReconnect"])
		}
	}
}
