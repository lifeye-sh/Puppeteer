package projectiis

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
)

// ProxyPackage creates the complete site content. Only the port registered on
// the local Agent is variable. Request data cannot supply a destination host.
func ProxyPackage(port int) ([]byte, error) {
	config, err := proxyConfig(port)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	archive := zip.NewWriter(&buf)
	entry, err := archive.Create("web.config")
	if err != nil {
		return nil, err
	}
	if _, err = entry.Write(config); err != nil {
		return nil, err
	}
	if err = archive.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func proxyConfig(port int) ([]byte, error) {
	if port < 1024 || port > 65535 {
		return nil, ErrInvalid
	}
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="utf-8"?>
<configuration>
  <system.webServer>
    <rewrite>
      <rules>
        <clear />
        <rule name="ReleaseCenterLoopback" stopProcessing="true">
          <match url="(.*)" />
          <action type="Rewrite" url="http://127.0.0.1:%d/{R:1}" appendQueryString="true" />
        </rule>
      </rules>
    </rewrite>
  </system.webServer>
</configuration>
`, port), nil
}

// VerifyProxyPackage runs before any deployment journal or site is changed.
func VerifyProxyPackage(port int, data []byte) error {
	want, err := proxyConfig(port)
	if err != nil {
		return err
	}
	if len(data) > 65536 {
		return ErrInvalid
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 1 {
		return ErrInvalid
	}
	f := z.File[0]
	if f.Name != "web.config" || !f.Mode().IsRegular() || f.UncompressedSize64 != uint64(len(want)) {
		return ErrInvalid
	}
	file, err := f.Open()
	if err != nil {
		return ErrInvalid
	}
	defer file.Close()
	got, err := io.ReadAll(io.LimitReader(file, int64(len(want)+1)))
	if err != nil || !bytes.Equal(got, want) {
		return ErrInvalid
	}
	return nil
}
