//go:build boundaryprobe

// Package boundaryprobe breaks the import rule of its parent on purpose. The build tag
// keeps it out of every build. `make -f go.mk go-boundary-check` expects one finding for
// each import.
package boundaryprobe

import (
	_ "net"
	_ "net/http"
	_ "os"
	_ "os/exec"

	_ "golang.org/x/sys/windows"

	_ "github.com/BonzTM/nms-expeditions-online/internal/console"
	_ "github.com/BonzTM/nms-expeditions-online/internal/dns"
	_ "github.com/BonzTM/nms-expeditions-online/internal/hosts"
	_ "github.com/BonzTM/nms-expeditions-online/internal/identity"
	_ "github.com/BonzTM/nms-expeditions-online/internal/proxy"
	_ "github.com/BonzTM/nms-expeditions-online/internal/session"
	_ "github.com/BonzTM/nms-expeditions-online/internal/truststore"
)
