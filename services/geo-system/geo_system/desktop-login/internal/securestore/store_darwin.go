//go:build darwin

package securestore

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>
#include <stdlib.h>
#include <string.h>

static CFStringRef geoString(const char *value) {
    return CFStringCreateWithCString(kCFAllocatorDefault, value, kCFStringEncodingUTF8);
}

static CFMutableDictionaryRef geoQuery(const char *service, const char *account) {
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(
        kCFAllocatorDefault, 0,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (query == NULL) return NULL;
    CFStringRef serviceValue = geoString(service);
    CFStringRef accountValue = geoString(account);
    if (serviceValue == NULL || accountValue == NULL) {
        if (serviceValue != NULL) CFRelease(serviceValue);
        if (accountValue != NULL) CFRelease(accountValue);
        CFRelease(query);
        return NULL;
    }
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, serviceValue);
    CFDictionarySetValue(query, kSecAttrAccount, accountValue);
    CFRelease(serviceValue);
    CFRelease(accountValue);
    return query;
}

static OSStatus geoKeychainGet(
    const char *service, const char *account, void **output, CFIndex *outputLength) {
    *output = NULL;
    *outputLength = 0;
    CFMutableDictionaryRef query = geoQuery(service, account);
    if (query == NULL) return errSecAllocate;
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    CFDictionarySetValue(query, kSecMatchLimit, kSecMatchLimitOne);
    CFTypeRef result = NULL;
    OSStatus status = SecItemCopyMatching(query, &result);
    CFRelease(query);
    if (status != errSecSuccess) return status;
    if (result == NULL || CFGetTypeID(result) != CFDataGetTypeID()) {
        if (result != NULL) CFRelease(result);
        return errSecDecode;
    }
    CFDataRef data = (CFDataRef)result;
    CFIndex length = CFDataGetLength(data);
    if (length > 0) {
        void *copy = malloc((size_t)length);
        if (copy == NULL) {
            CFRelease(result);
            return errSecAllocate;
        }
        memcpy(copy, CFDataGetBytePtr(data), (size_t)length);
        *output = copy;
    }
    *outputLength = length;
    CFRelease(result);
    return errSecSuccess;
}

static OSStatus geoKeychainPut(
    const char *service, const char *account, const void *bytes, CFIndex length) {
    CFMutableDictionaryRef query = geoQuery(service, account);
    if (query == NULL) return errSecAllocate;
    CFDataRef data = CFDataCreate(kCFAllocatorDefault, (const UInt8 *)bytes, length);
    if (data == NULL) {
        CFRelease(query);
        return errSecAllocate;
    }
    const void *keys[] = { kSecValueData };
    const void *values[] = { data };
    CFDictionaryRef attributes = CFDictionaryCreate(
        kCFAllocatorDefault, keys, values, 1,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    OSStatus status = attributes == NULL
        ? errSecAllocate
        : SecItemUpdate(query, attributes);
    if (attributes != NULL) CFRelease(attributes);
    if (status == errSecItemNotFound) {
        CFDictionarySetValue(query, kSecValueData, data);
        CFDictionarySetValue(
            query, kSecAttrAccessible, kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly);
        status = SecItemAdd(query, NULL);
    }
    CFRelease(data);
    CFRelease(query);
    return status;
}

static OSStatus geoKeychainDelete(const char *service, const char *account) {
    CFMutableDictionaryRef query = geoQuery(service, account);
    if (query == NULL) return errSecAllocate;
    OSStatus status = SecItemDelete(query);
    CFRelease(query);
    return status;
}

static OSStatus geoErrSecSuccess(void) { return errSecSuccess; }
static OSStatus geoErrSecItemNotFound(void) { return errSecItemNotFound; }
*/
import "C"

import (
	"fmt"
	"unsafe"
)

type darwinKeychainStore struct{}

func New() (Store, error) {
	return &darwinKeychainStore{}, nil
}

func (s *darwinKeychainStore) Get(name string) ([]byte, error) {
	if !validName(name) {
		return nil, fmt.Errorf("invalid secure value name")
	}
	service := C.CString(darwinKeychainService)
	account := C.CString(name)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	var output unsafe.Pointer
	var length C.CFIndex
	status := C.geoKeychainGet(service, account, &output, &length)
	if status == C.geoErrSecItemNotFound() {
		return nil, ErrNotFound
	}
	if status != C.geoErrSecSuccess() {
		return nil, keychainError("read", status)
	}
	if output != nil {
		defer C.free(output)
	}
	if length < 0 || uint64(length) > uint64(^uint(0)>>1) {
		return nil, fmt.Errorf("macOS Keychain returned an invalid value length")
	}
	return C.GoBytes(output, C.int(length)), nil
}

func (s *darwinKeychainStore) Put(name string, value []byte) error {
	if !validName(name) {
		return fmt.Errorf("invalid secure value name")
	}
	service := C.CString(darwinKeychainService)
	account := C.CString(name)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	var bytes unsafe.Pointer
	if len(value) > 0 {
		bytes = C.CBytes(value)
		defer C.free(bytes)
	}
	status := C.geoKeychainPut(service, account, bytes, C.CFIndex(len(value)))
	if status != C.geoErrSecSuccess() {
		return keychainError("write", status)
	}
	return nil
}

func (s *darwinKeychainStore) Delete(name string) error {
	if !validName(name) {
		return fmt.Errorf("invalid secure value name")
	}
	service := C.CString(darwinKeychainService)
	account := C.CString(name)
	defer C.free(unsafe.Pointer(service))
	defer C.free(unsafe.Pointer(account))
	status := C.geoKeychainDelete(service, account)
	if status == C.geoErrSecItemNotFound() || status == C.geoErrSecSuccess() {
		return nil
	}
	return keychainError("delete", status)
}

func keychainError(operation string, status C.OSStatus) error {
	return fmt.Errorf("macOS Keychain %s failed (OSStatus %d)", operation, int32(status))
}
