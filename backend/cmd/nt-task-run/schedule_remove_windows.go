//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

func removeWindowsSchedule(ctx context.Context, name, exe, state string, out io.Writer) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	program := filepath.Join(system, "schtasks.exe")
	xmlBytes, err := exec.CommandContext(ctx, program, "/Query", "/TN", name, "/XML").Output()
	if err != nil {
		return err
	}
	if len(xmlBytes) > 128<<10 {
		return errors.New("unexpected scheduler XML size")
	}
	if len(xmlBytes) > 2 && (xmlBytes[0] == 0xff && xmlBytes[1] == 0xfe || xmlBytes[1] == 0) {
		if xmlBytes[0] == 0xff {
			xmlBytes = xmlBytes[2:]
		}
		if len(xmlBytes)%2 != 0 {
			return errors.New("invalid scheduler XML")
		}
		text := make([]uint16, len(xmlBytes)/2)
		for i := range text {
			text[i] = binary.LittleEndian.Uint16(xmlBytes[2*i:])
		}
		xmlBytes = []byte(string(utf16.Decode(text)))
	}
	xmlBytes = bytes.TrimPrefix(xmlBytes, []byte{0xef, 0xbb, 0xbf})
	decoder := xml.NewDecoder(bytes.NewReader(xmlBytes))
	decoder.CharsetReader = func(encoding string, r io.Reader) (io.Reader, error) {
		if strings.EqualFold(encoding, "UTF-16") {
			return r, nil
		}
		return nil, errors.New("unexpected scheduler encoding")
	}
	var task struct {
		Actions []struct {
			Exec []struct {
				Command   string
				Arguments string
			}
			Other []struct{} `xml:",any"`
		} `xml:"Actions"`
	}
	if err = decoder.Decode(&task); err != nil {
		return err
	}
	if len(task.Actions) != 1 || len(task.Actions[0].Exec) != 1 || len(task.Actions[0].Other) != 0 {
		return errors.New("task actions no longer match this binding")
	}
	action := task.Actions[0].Exec[0]
	if !strings.EqualFold(action.Command, exe) || action.Arguments != windows.ComposeCommandLine([]string{"tick", "-state", state}) {
		return errors.New("registered task changed; inspect it before removal")
	}
	cmd := exec.CommandContext(ctx, program, "/Delete", "/TN", name, "/F")
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}
