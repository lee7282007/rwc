package storagehealth

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

const remountSupported = true

// platformRunner runs a command and returns its standard output; a failure
// carries the command's standard error.
var platformRunner Runner = func(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out, fmt.Errorf("%w: %s", err, msg)
		}
		return out, err
	}
	return out, nil
}
