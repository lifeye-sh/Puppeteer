package application

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/websocket"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"puppeteer/backend/internal/modules/connectivity"
	"puppeteer/backend/internal/modules/identity"
	"puppeteer/backend/internal/modules/resource"
	"puppeteer/backend/internal/modules/session"
	"puppeteer/backend/internal/modules/storage"
	"puppeteer/backend/internal/platform/fault"
	"puppeteer/backend/internal/platform/guac"
	"strconv"
	"strings"
	"sync"
	"time"
)

func graphicsClientFailure(operation string, err error) string {
	var closed *websocket.CloseError
	if errors.As(err, &closed) {
		switch {
		case closed.Code == 4001 && closed.Text == "resize":
			return "viewport_resized"
		case closed.Code == websocket.CloseAbnormalClosure:
			return "client_transport_lost"
		default:
			return "client_disconnected"
		}
	}
	var timeout net.Error
	if errors.As(err, &timeout) {
		if timeout.Timeout() {
			return "client_" + operation + "_timeout"
		}
		return "client_transport_lost"
	}
	return "client_disconnected"
}

func rdpRetryable(reason string) bool {
	switch reason {
	case "viewport_resized", "client_transport_lost", "client_read_timeout", "client_write_timeout",
		"guacd_unavailable", "graphics_target_unavailable", "graphics_transport_lost",
		"graphics_control_write_failed", "clipboard_transport", "server_shutdown":
		return true
	}
	return false
}

// Only the persisted outcome permits opening a replacement. A close frame
// may be lost on the network or race an administrator terminating the session.
func rdpReconnect(v session.Session, actor string) string {
	if v.Protocol != "rdp" || actor != v.ActorID || v.Terminate {
		return "stop"
	}
	if v.ClosedAt == nil {
		return "wait"
	}
	if v.Reason == "guacd_unavailable" || v.Reason == "graphics_target_unavailable" || (v.ConnectedAt != nil && rdpRetryable(v.Reason)) {
		return "retry"
	}
	return "stop"
}

func initialRDPSize(query url.Values, quality guac.Quality) (int, int, bool) {
	widths, heights := query["graphicsWidth"], query["graphicsHeight"]
	if len(widths) == 0 && len(heights) == 0 {
		if quality.Name == "legacy" {
			return 1280, 720, true
		}
		return quality.Width, quality.Height, true
	}
	if len(widths) != 1 || len(heights) != 1 {
		return 0, 0, false
	}
	width, werr := strconv.ParseUint(widths[0], 10, 16)
	height, herr := strconv.ParseUint(heights[0], 10, 16)
	if werr != nil || herr != nil || width < 200 || height < 200 || width > 8192 || height > 8192 {
		return 0, 0, false
	}
	w, h := quality.ClampSize(int(width), int(height))
	return max(200, w), max(200, h), true
}

// graphicsRelay is a single-use private TCP bridge. guacd cannot choose another
// destination: the target is already dialed through the authorized asset route.
func graphicsRelay(ctx context.Context, upstream net.Conn, peer net.IP) (*net.TCPListener, error) {
	listener, e := net.ListenTCP("tcp", &net.TCPAddr{Port: 0})
	if e != nil {
		return nil, e
	}
	_ = listener.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		defer listener.Close()
		defer upstream.Close()
		stop := context.AfterFunc(ctx, func() { listener.Close(); upstream.Close() })
		defer stop()
		for {
			conn, e := listener.AcceptTCP()
			if e != nil {
				return
			}
			if !conn.RemoteAddr().(*net.TCPAddr).IP.Equal(peer) {
				conn.Close()
				continue
			}
			listener.Close()
			defer conn.Close()
			stopConn := context.AfterFunc(ctx, func() { conn.Close() })
			defer stopConn()
			done := make(chan struct{})
			go func() { io.Copy(upstream, conn); upstream.Close(); conn.Close(); close(done) }()
			io.Copy(conn, upstream)
			conn.Close()
			upstream.Close()
			<-done
			return
		}
	}()
	return listener, nil
}

func (a *App) graphicsSession(r *http.Request, l *liveSession, v session.Session, asset resource.Asset, state *string) error {
	ctx, id := l.ctx, v.ID
	query := r.URL.Query()
	rawTransport := query.Get("graphicsTransport") == "raw"
	quality, validQuality := guac.DisplayQuality(query.Get("graphicsQuality"))
	connectionStarted := time.Now()
	stage := func(name, label string) func(error) {
		started := time.Now()
		report := func(status string, elapsed int64) {
			if query.Get("graphicsDiagnostics") == "1" {
				data, _ := json.Marshal(map[string]any{"stage": name, "label": label, "status": status, "elapsedMs": elapsed})
				_ = l.send('P', string(data))
			}
		}
		report("running", 0)
		return func(err error) {
			status := "succeeded"
			if err != nil {
				status = "failed"
				var timeout net.Error
				if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
					status = "timeout"
				}
			}
			elapsed := time.Since(started).Milliseconds()
			log.Printf("graphics_connect_stage session=%s stage=%s status=%s elapsed_ms=%d total_ms=%d quality=%s", id, name, status, elapsed, time.Since(connectionStarted).Milliseconds(), quality.Name)
			report(status, elapsed)
		}
	}
	fail := func(reason, message string) error { _ = l.send('0', message); l.stop(reason); return nil }
	if previous := query.Get("graphicsPreviousSession"); asset.Protocol == "rdp" && previous != "" {
		if !resource.ValidID(previous) {
			return fail("invalid_predecessor", "原远程桌面会话无效")
		}
		err := a.db.Within(ctx, func(c context.Context) error {
			old, err := a.sessions.Get(c, previous)
			if err != nil {
				return err
			}
			if rdpReconnect(old, v.ActorID) != "retry" || old.AssetID != v.AssetID || old.AssetVersion != v.AssetVersion ||
				old.CredentialVersion != v.CredentialVersion || old.Readonly != v.Readonly {
				return fault.Denied
			}
			return a.sessions.InheritActivity(c, id, previous)
		})
		if err != nil {
			if errors.Is(err, session.ErrIdle) {
				return fail("idle_timeout", "会话因长时间无操作已断开，请重新连接")
			}
			return fail("invalid_predecessor", "原远程桌面会话已结束，无法自动恢复")
		}
	}
	if !validQuality {
		return fail("graphics_quality_invalid", "未知的远程桌面画质档位")
	}
	var width, height int
	if asset.Protocol == "rdp" {
		var ok bool
		width, height, ok = initialRDPSize(query, quality)
		if !ok {
			return fail("graphics_size_invalid", "远程桌面初始尺寸无效")
		}
	}
	if a.config.GuacdAddr == "" || a.config.GuacdRelayHost == "" {
		return fail("graphics_unavailable", "图形连接服务未配置")
	}
	dc, cancel := context.WithTimeout(ctx, time.Duration(asset.ConnectTimeout)*time.Second)
	defer cancel()
	finishStage := stage("control", "连接图形服务")
	control, e := (&net.Dialer{}).DialContext(dc, "tcp", a.config.GuacdAddr)
	finishStage(e)
	if e != nil {
		return fail("guacd_unavailable", "图形连接服务不可用")
	}
	defer control.Close()
	stop := context.AfterFunc(ctx, func() { control.Close() })
	defer stop()
	authorize := func(c context.Context) error { _, e := a.checkLive(c, v, token(r)); return e }
	var transport connectivity.Dialer = connectivity.DialTCP
	switch {
	case asset.AgentID != "":
		transport = func(c context.Context, h string, p int) (net.Conn, error) {
			return a.connectivity.DialAgent(ctx, c, asset.AgentID, id, h, p, authorize)
		}
	case asset.JumpID != "":
		transport = a.jumpDialer(ctx, asset.JumpID, v.ActorID, id)
	case asset.GatewayGroupID != "":
		transport = a.groupDialer(ctx, asset.GatewayGroupID, v.ActorID, id, authorize)
	case asset.ProxyID != "":
		transport = a.proxyDialer(ctx, asset.ProxyID, v.ActorID, id)
	}
	finishStage = stage("target", "连接目标端口与网关路径")
	target, e := transport(dc, asset.Host, asset.Port)
	finishStage(e)
	if e != nil {
		var networkErr net.Error
		if asset.Protocol == "rdp" && !errors.As(e, &networkErr) {
			return fail("graphics_route_failed", "无法建立已授权的目标连接，请检查网关路径和访问权限")
		}
		return fail("graphics_target_unavailable", "无法连接目标端口或网关路径；请查看分阶段耗时，目标拨号与图形服务连接共用资产连接超时")
	}
	defer target.Close()
	relay, e := graphicsRelay(ctx, target, control.RemoteAddr().(*net.TCPAddr).IP)
	if e != nil {
		return fail("graphics_relay_failed", "无法建立图形连接通道")
	}
	defer relay.Close()
	values := map[string]string{"hostname": a.config.GuacdRelayHost, "port": strconv.Itoa(relay.Addr().(*net.TCPAddr).Port), "read-only": strconv.FormatBool(v.Readonly), "security": "nla", "ignore-cert": "false", "cert-fingerprints": guac.CertificateFingerprints(asset.CertFingerprint), "disable-copy": "true", "disable-paste": "true", "enable-drive": "false", "enable-printing": "false", "enable-audio": "false", "disable-audio": "true", "color-depth": "24", "enable-wallpaper": "false"}
	if asset.Protocol == "rdp" {
		values["width"], values["height"] = strconv.Itoa(width), strconv.Itoa(height)
		quality.Apply(values)
	}
	if asset.Protocol == "rdp" && asset.RDPSecurity == "rdp" {
		values["security"] = "rdp"
		delete(values, "cert-fingerprints")
	}
	if asset.Protocol == "rdp" {
		policy, err := storage.New(a.db).Policy(ctx, v.ActorID)
		if err != nil {
			return fail("policy_unavailable", "通道策略不可用")
		}
		values["disable-copy"] = strconv.FormatBool(!policy.Copy)
		values["disable-paste"] = strconv.FormatBool(v.Readonly || !policy.Paste)
		if a.config.RDPDriveEnabled {
			if _, e := storage.New(a.db).BindSession(ctx, v.ActorID, id); e != nil {
				return fail("storage_unavailable", "用户共享存储不可用")
			}
			values["enable-drive"] = "true"
			values["drive-path"] = "/mnt/nt-rdp/" + id
			values["drive-name"] = "MyZone"
			values["create-drive-path"] = "false"
			values["disable-upload"] = strconv.FormatBool(v.Readonly || !policy.Upload)
			values["disable-download"] = strconv.FormatBool(!policy.Download)
		}
	}
	finishStage = stage("credential", "读取授权凭据")
	e = a.db.Within(ctx, func(c context.Context) error {
		cred, password, e := a.vault.GraphicsAuth(c, asset.CredentialID, v.ActorID, id)
		if e != nil {
			return e
		}
		if cred.Version != v.CredentialVersion {
			return fault.Denied
		}
		values["username"] = cred.Username
		values["password"] = password
		return nil
	})
	finishStage(e)
	if e != nil {
		return fail("credential_unavailable", "图形会话需要有效的密码凭据")
	}
	_ = control.SetDeadline(time.Now().Add(20 * time.Second))
	finishStage = stage("handshake", "协商图形协议")
	reader, e := guac.Handshake(control, asset.Protocol, values)
	clear(values)
	finishStage(e)
	if e != nil {
		return fail("graphics_handshake_failed", "图形连接握手失败，请检查服务、认证方式和证书指纹")
	}
	_ = control.SetDeadline(time.Time{})
	if e = a.db.Within(ctx, func(c context.Context) error {
		if e := a.sessions.Connected(c, id); e != nil {
			return e
		}
		return a.audit.AccessState(c, id, "connected", "", false)
	}); e != nil {
		return fail("audit_unavailable", "无法创建会话审计")
	}
	*state = "closed"
	if e = l.send('3', id); e != nil {
		l.stop(graphicsClientFailure("write", e))
		return nil
	}
	var controlMu sync.Mutex
	writeControl := func(parts ...string) error {
		controlMu.Lock()
		defer controlMu.Unlock()
		_ = control.SetWriteDeadline(time.Now().Add(3 * time.Second))
		for _, part := range parts {
			if _, e := io.WriteString(control, part); e != nil {
				return e
			}
		}
		return nil
	}
	var clipboard guac.Clipboard
	batches := guac.NewBatchReader(ctx, reader)
	var instructionCount, batchCount, wireBytes int64
	var recordTime, sendTime, recordMax, sendMax time.Duration
	var recordedBytes, maxBatchBytes int64
	var firstFrame bool
	var desktopWidth, desktopHeight int
	finishFirstFrame := stage("first_frame", "等待远端认证与首帧")
	var firstFrameOnce sync.Once
	reportFirstFrame := func(err error) { firstFrameOnce.Do(func() { finishFirstFrame(err) }) }
	done := make(chan struct{})
	go func() {
		defer close(done)
		payload := make([]byte, 0, 64*1024)
		for {
			batch, e := batches.Read()
			if e != nil {
				reportFirstFrame(e)
				var networkErr net.Error
				if asset.Protocol == "rdp" && (errors.Is(e, io.EOF) || errors.As(e, &networkErr)) {
					l.stop("graphics_transport_lost")
				} else {
					l.stop("remote_closed")
				}
				return
			}
			// Reuse only after synchronous persistence and websocket write complete.
			if cap(payload) > 64*1024 {
				payload = make([]byte, 0, 64*1024)
			} else {
				payload = payload[:0]
			}
			instructionCount += int64(len(batch))
			for _, instruction := range batch {
				if asset.Protocol == "rdp" {
					if !firstFrame && desktopWidth == 0 && len(instruction) == 4 && instruction[0] == "size" && instruction[1] == "0" {
						w, ew := strconv.ParseUint(instruction[2], 10, 16)
						h, eh := strconv.ParseUint(instruction[3], 10, 16)
						if ew == nil && eh == nil && w > 0 && h > 0 {
							desktopWidth, desktopHeight = int(w), int(h)
						}
					}
					if instruction[0] == "disconnect" {
						l.stop("remote_session_closed")
						return
					}
					// The drive is managed through authenticated storage APIs. Never
					// expose guacd's filesystem-object upload/download API to browsers.
					if instruction[0] == "filesystem" {
						continue
					}
					// guacd only acknowledges clipboard errors, not successful pastes.
					// Surface rejection without leaking it into graphics or recording.
					if len(instruction) == 4 && instruction[0] == "ack" && instruction[1] == guac.ClipboardInputStream {
						if instruction[3] != "0" {
							_ = l.send('6', "剪贴板传输被网关拒绝，请重新连接后重试")
						}
						continue
					}
					if handled, text, reply := clipboard.Handle(instruction); handled {
						if reply != nil {
							if e := writeControl(guac.Encode(reply...)); e != nil {
								l.stop("clipboard_transport")
								return
							}
						}
						policy, err := storage.New(a.db).Policy(ctx, v.ActorID)
						if err != nil {
							l.stop("policy_unavailable")
							return
						}
						if text != nil && policy.Copy && a.enforcePolicy(ctx, &identity.User{ID: v.ActorID}, v.AssetID, v.ClientIP, "copy", "") == nil {
							_ = l.send('8', base64.StdEncoding.EncodeToString(text))
						}
						continue
					}
				}
				// No server-provided file, clipboard or pipe can reach the browser.
				switch instruction[0] {
				case "clipboard", "file", "pipe", "filesystem", "audio", "video":
					l.stop("unsupported_graphics_channel")
					return
				case "error":
					reportFirstFrame(guac.ErrProtocol)
					*state = "failed"
					// Guacamole UPSTREAM_TIMEOUT / NOT_FOUND / UNAVAILABLE. A
					// session timeout, logoff, conflict or auth error stays final.
					if asset.Protocol == "rdp" && len(instruction) == 3 && (instruction[2] == "514" || instruction[2] == "519" || instruction[2] == "520") {
						_ = l.send('0', "远程桌面暂时无法连接")
						l.stop("graphics_transport_lost")
						return
					}
					_ = l.send('0', "远端图形连接失败，请检查凭据、服务状态和证书指纹")
					l.stop("graphics_remote_error")
					return
				}
				payload = guac.AppendEncode(payload, instruction...)
			}
			if len(payload) == 0 {
				continue
			}
			c, finish := context.WithTimeout(ctx, 3*time.Second)
			recordStarted := time.Now()
			e = a.audit.Record(c, id, "graphics", time.Since(l.started).Milliseconds(), payload)
			finish()
			recordElapsed := time.Since(recordStarted)
			recordTime += recordElapsed
			recordMax = max(recordMax, recordElapsed)
			if e != nil {
				l.stop("recording_failed")
				return
			}
			batchCount++
			recordedBytes += int64(len(payload))
			maxBatchBytes = max(maxBatchBytes, int64(len(payload)))
			sendStarted := time.Now()
			if rawTransport {
				wireBytes += int64(1 + len(payload))
				e = l.send('G', string(payload))
			} else {
				wireBytes += int64(1 + base64.StdEncoding.EncodedLen(len(payload)))
				e = l.send('7', base64.StdEncoding.EncodeToString(payload))
			}
			sendElapsed := time.Since(sendStarted)
			sendTime += sendElapsed
			sendMax = max(sendMax, sendElapsed)
			if e != nil {
				l.stop(graphicsClientFailure("write", e))
				return
			}
			if !firstFrame && batch[len(batch)-1][0] == "sync" {
				firstFrame = true
				reportFirstFrame(nil)
				dimensions := ""
				if asset.Protocol == "rdp" {
					dimensions = fmt.Sprintf(" requested_width=%d requested_height=%d", width, height)
					if desktopWidth > 0 {
						dimensions += fmt.Sprintf(" actual_width=%d actual_height=%d", desktopWidth, desktopHeight)
					}
				}
				log.Printf("graphics_first_frame session=%s elapsed_ms=%d quality=%s%s", id, time.Since(connectionStarted).Milliseconds(), quality.Name, dimensions)
			}
		}
	}()
	defer func() {
		l.cancel()
		control.Close()
		<-done
		log.Printf("graphics_transport_stats session=%s raw=%t instructions=%d batches=%d wire_bytes_attempted=%d record_ms=%d send_ms=%d record_max_ms=%d send_max_ms=%d recorded_bytes=%d max_batch_bytes=%d first_frame=%t", id, rawTransport, instructionCount, batchCount, wireBytes, recordTime.Milliseconds(), sendTime.Milliseconds(), recordMax.Milliseconds(), sendMax.Milliseconds(), recordedBytes, maxBatchBytes, firstFrame)
	}()
	l.ws.SetReadLimit(32768)
	for {
		_ = l.ws.SetReadDeadline(time.Now().Add(60 * time.Second))
		kind, data, e := l.ws.ReadMessage()
		if e != nil {
			l.stop(graphicsClientFailure("read", e))
			return nil
		}
		if kind != websocket.TextMessage || len(data) == 0 {
			return fail("invalid_frame", "图形输入格式无效")
		}
		if data[0] == '9' && len(data) <= 32 {
			// Forward actual browser liveness to guacd, whose input idle timeout
			// is independent of our WebSocket deadline. Do not wait behind a slow
			// display write to echo this heartbeat (graphics clients ignore echoes).
			// nop does not acknowledge rendered frames or refresh user activity.
			if e = writeControl(guac.Encode("nop")); e != nil {
				l.stop("graphics_control_write_failed")
				return nil
			}
			continue
		}
		if data[0] == '8' {
			if e = a.enforcePolicy(ctx, &identity.User{ID: v.ActorID}, v.AssetID, v.ClientIP, "paste", ""); e != nil {
				return fail("clipboard_denied", "策略禁止写入剪贴板")
			}
			policy, err := storage.New(a.db).Policy(ctx, v.ActorID)
			if err != nil {
				return err
			}
			if asset.Protocol != "rdp" || v.Readonly || !policy.Paste {
				return fail("clipboard_denied", "只读会话禁止写入剪贴板")
			}
			parts, ok := guac.ClipboardInput(string(data[1:]))
			if !ok {
				return fail("clipboard_limit", "剪贴板仅支持 16 KiB 以内的纯文本")
			}
			if e = a.sessionActivity(l, id); e != nil {
				return nil
			}
			if e := writeControl(parts...); e != nil {
				l.stop("graphics_control_write_failed")
				return nil
			}
			continue
		}
		if data[0] != '7' && !(rawTransport && data[0] == 'G') {
			return fail("invalid_frame", "不支持的图形输入")
		}
		raw := data[1:]
		e = nil
		if data[0] == '7' {
			raw, e = base64.StdEncoding.DecodeString(string(data[1:]))
		}
		if e != nil {
			return fail("invalid_frame", "图形输入编码无效")
		}
		parser := guac.NewReader(strings.NewReader(string(raw)))
		p, e := parser.Read()
		if e != nil {
			return fail("invalid_frame", "图形输入格式无效")
		}
		if string(raw) != guac.Encode(p...) {
			return fail("invalid_frame", "每帧只能包含一条图形指令")
		}
		if !guac.InputAllowed(p, v.Readonly) {
			return fail("graphics_input_denied", "只读或通道策略禁止此操作")
		}
		if p[0] == "size" && asset.Protocol == "rdp" {
			// Older browsers send viewport updates. The RDP surface is negotiated
			// once per connection; adaptive clients reattach with the new size.
			continue
		}
		if p[0] == "key" || p[0] == "mouse" || p[0] == "touch" {
			if e = a.sessionActivity(l, id); e != nil {
				return nil
			}
		}
		if e = writeControl(guac.Encode(p...)); e != nil {
			l.stop("graphics_control_write_failed")
			return nil
		}
	}
}
