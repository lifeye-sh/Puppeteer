package projectiis

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func TestRegisteredProxyPackage(t *testing.T) {
	s := fixture()
	s.UpstreamPort = 3000
	scope := Scope{Mode: "iis-proxy", Site: s}
	hash, err := scope.Digest()
	if err != nil {
		t.Fatal(err)
	}
	next := scope
	next.Site.UpstreamPort++
	other, err := next.Digest()
	if err != nil || other == hash {
		t.Fatal("upstream missing from local registration")
	}
	data, err := ProxyPackage(3000)
	if err != nil || VerifyProxyPackage(3000, data) != nil {
		t.Fatal(err)
	}
	if VerifyProxyPackage(3001, data) == nil {
		t.Fatal("accepted a different backend")
	}
	for _, port := range []int{0, 1023, 65536, s.Bindings[0].Port} {
		next.Site.UpstreamPort = port
		if _, err := next.Digest(); err == nil {
			t.Fatal("accepted upstream", port)
		}
	}
	scope.Mode = "iis-static"
	if _, err = scope.Digest(); err == nil {
		t.Fatal("proxy config accepted for static site")
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	f, _ := z.Create("web.config")
	config, _ := proxyConfig(3000)
	f.Write([]byte(strings.Replace(string(config), "127.0.0.1", "127.0.0.2", 1)))
	z.Close()
	if VerifyProxyPackage(3000, b.Bytes()) == nil {
		t.Fatal("accepted a modified rewrite destination")
	}
}
