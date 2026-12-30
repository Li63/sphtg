package selfmedia

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"sync"
)

var processDigest struct {
	sync.Once
	value string
}

func runningGoDigest() string {
	processDigest.Do(func() {
		// Linux resolves this to the inode that started the current process, even
		// if a release later replaces the path on disk.
		path := "/proc/self/exe"
		if _, err := os.Stat(path); err != nil {
			path, err = os.Executable()
			if err != nil {
				return
			}
		}
		file, err := os.Open(path)
		if err != nil {
			return
		}
		defer file.Close()
		hash := sha256.New()
		if _, err = io.Copy(hash, file); err == nil {
			processDigest.value = hex.EncodeToString(hash.Sum(nil))
		}
	})
	return processDigest.value
}

func combinedExecutorRevision(goDigest, pythonDigest string) string {
	if !validExecutableDigest(goDigest) || !validExecutableDigest(pythonDigest) {
		return ""
	}
	// Fits the existing VARCHAR(40). The full executable SHA256 values are
	// retained by the release manifest; both halves are needed for attribution.
	return "g" + goDigest[:16] + "p" + pythonDigest[:16]
}

func validExecutableDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			if char < 'a' || char > 'f' {
				return false
			}
		}
	}
	return true
}

func (s *Service) onlineExecutorRevision() string {
	if s.pyClient == nil {
		return ""
	}
	pythonDigest := s.pyClient.RunningExecutableSHA256()
	if !validExecutableDigest(pythonDigest) {
		return ""
	}
	return combinedExecutorRevision(runningGoDigest(), pythonDigest)
}
