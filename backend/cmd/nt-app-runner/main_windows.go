//go:build windows

package main

import (
	"flag"
	"fmt"
	"os"
	"puppeteer/backend/internal/platform/projectwrapper"
)

func main() {
	service := flag.String("service", "", "owned SCM service name")
	config := flag.String("config", "", "immutable wrapper configuration")
	digest := flag.String("config-sha256", "", "approved configuration digest")
	flag.Parse()
	if flag.NArg() != 0 || *service == "" || *config == "" || *digest == "" {
		fmt.Fprintln(os.Stderr, "invalid application service arguments")
		os.Exit(2)
	}
	if e := projectwrapper.Run(*service, *config, *digest); e != nil {
		fmt.Fprintln(os.Stderr, "application service failed")
		os.Exit(1)
	}
}
