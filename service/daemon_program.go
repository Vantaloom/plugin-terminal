package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

// daemonProgram is what the terminal daemon runs from: a copy of this program in the data directory, one directory per
// build. The daemon lives through updates of the plugin, and Windows does not let go of the file of a running program, so
// running it from the package would keep the old version from being removed.
func daemonProgram(dataDir, program string) (string, error) {
	if dataDir == "" || program == "" {
		return "", errors.New("terminal: no program to run the terminal daemon (vantaloom-pty) from")
	}
	src, err := os.Open(program)
	if err != nil {
		return "", fmt.Errorf("read the program of the terminal daemon (vantaloom-pty): %w", err)
	}
	defer src.Close()
	sum := sha256.New()
	size, err := io.Copy(sum, src)
	if err != nil {
		return "", fmt.Errorf("read the program of the terminal daemon (vantaloom-pty): %w", err)
	}
	root := filepath.Join(dataDir, "pty", "program")
	dir := filepath.Join(root, hex.EncodeToString(sum.Sum(nil))[:16])
	out := filepath.Join(dir, "vantaloom-pty")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	if st, err := os.Stat(out); err == nil && st.Size() == size {
		return out, nil
	}
	// No daemon runs when this is called, so the copies of earlier builds are free. One that is not goes next time.
	if old, err := os.ReadDir(root); err == nil {
		for _, entry := range old {
			_ = os.RemoveAll(filepath.Join(root, entry.Name()))
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	tmp, err := os.OpenFile(out+".part", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(tmp, src)
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", fmt.Errorf("copy the terminal daemon (vantaloom-pty): %w", err)
	}
	if err := os.Rename(tmp.Name(), out); err != nil {
		return "", fmt.Errorf("copy the terminal daemon (vantaloom-pty): %w", err)
	}
	return out, nil
}
