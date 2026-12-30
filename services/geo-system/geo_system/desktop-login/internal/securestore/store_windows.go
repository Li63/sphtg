//go:build windows

package securestore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cryptProtectUIForbidden = 0x1

var (
	crypt32                = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = crypt32.NewProc("CryptUnprotectData")
	dpapiOptionalEntropy   = []byte("geo-system:desktop-login:v1")
)

type dataBlob struct {
	Size uint32
	Data *byte
}

type dpapiStore struct {
	dir string
}

func New() (Store, error) {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return nil, errors.New("LOCALAPPDATA is empty")
	}
	dir := filepath.Join(base, "GeoSystem", "DesktopLogin", "secure")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create secure store: %w", err)
	}
	return &dpapiStore{dir: dir}, nil
}

func (s *dpapiStore) Get(name string) ([]byte, error) {
	path, err := s.path(name)
	if err != nil {
		return nil, err
	}
	ciphertext, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read secure value: %w", err)
	}
	return unprotect(ciphertext)
}

func (s *dpapiStore) Put(name string, value []byte) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	ciphertext, err := protect(value)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(s.dir, name+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create secure temporary file: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(ciphertext); err != nil {
		_ = temporary.Close()
		return fmt.Errorf("write secure value: %w", err)
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	from, err := windows.UTF16PtrFromString(temporaryPath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return fmt.Errorf("replace secure value: %w", err)
	}
	return nil
}

func (s *dpapiStore) Delete(name string) error {
	path, err := s.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *dpapiStore) path(name string) (string, error) {
	if !validName(name) {
		return "", errors.New("invalid secure value name")
	}
	return filepath.Join(s.dir, name+".bin"), nil
}

func protect(plain []byte) ([]byte, error) {
	input := blob(plain)
	entropy := blob(dpapiOptionalEntropy)
	var output dataBlob
	result, _, callErr := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&input)), 0, uintptr(unsafe.Pointer(&entropy)), 0, 0,
		cryptProtectUIForbidden, uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(plain)
	runtime.KeepAlive(dpapiOptionalEntropy)
	if result == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", callErr)
	}
	return copyAndFree(output), nil
}

func unprotect(ciphertext []byte) ([]byte, error) {
	input := blob(ciphertext)
	entropy := blob(dpapiOptionalEntropy)
	var output dataBlob
	result, _, callErr := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&input)), 0, uintptr(unsafe.Pointer(&entropy)), 0, 0,
		cryptProtectUIForbidden, uintptr(unsafe.Pointer(&output)),
	)
	runtime.KeepAlive(ciphertext)
	runtime.KeepAlive(dpapiOptionalEntropy)
	if result == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w", callErr)
	}
	return copyAndFree(output), nil
}

func blob(value []byte) dataBlob {
	if len(value) == 0 {
		return dataBlob{}
	}
	return dataBlob{Size: uint32(len(value)), Data: &value[0]}
}

func copyAndFree(value dataBlob) []byte {
	if value.Data == nil || value.Size == 0 {
		return nil
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(value.Data))))
	return append([]byte(nil), unsafe.Slice(value.Data, int(value.Size))...)
}
