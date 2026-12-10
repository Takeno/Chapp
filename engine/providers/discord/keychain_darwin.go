//go:build darwin && cgo

package discord

/*
#cgo LDFLAGS: -framework CoreFoundation -framework Security
#include <CoreFoundation/CoreFoundation.h>
#include <Security/Security.h>

static CFMutableDictionaryRef chapp_discord_keychain_query(CFStringRef account) {
    CFMutableDictionaryRef query = CFDictionaryCreateMutable(kCFAllocatorDefault, 4,
        &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
    if (query == NULL) return NULL;
    CFDictionarySetValue(query, kSecClass, kSecClassGenericPassword);
    CFDictionarySetValue(query, kSecAttrService, CFSTR("local.chapp.desktop.discord"));
    CFDictionarySetValue(query, kSecAttrAccount, account);
    return query;
}

static OSStatus chapp_discord_keychain_load(CFStringRef account, CFTypeRef *value) {
    CFMutableDictionaryRef query = chapp_discord_keychain_query(account);
    if (query == NULL) return errSecAllocate;
    CFDictionarySetValue(query, kSecReturnData, kCFBooleanTrue);
    OSStatus status = SecItemCopyMatching(query, value);
    CFRelease(query);
    return status;
}

static OSStatus chapp_discord_keychain_save(CFStringRef account, const UInt8 *bytes, CFIndex length) {
    CFMutableDictionaryRef query = chapp_discord_keychain_query(account);
    if (query == NULL) return errSecAllocate;
    CFMutableDataRef data = CFDataCreateMutable(kCFAllocatorDefault, 0);
    if (data == NULL) {
        CFRelease(query);
        return errSecAllocate;
    }
    CFDataAppendBytes(data, bytes, length);
    CFDictionarySetValue(query, kSecValueData, data);
    OSStatus status = SecItemAdd(query, NULL);
    if (status == errSecDuplicateItem) {
        CFDictionaryRemoveValue(query, kSecValueData);
        const void *keys[] = {kSecValueData};
        const void *values[] = {data};
        CFDictionaryRef changes = CFDictionaryCreate(kCFAllocatorDefault, keys, values, 1,
            &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
        if (changes == NULL) {
            status = errSecAllocate;
        } else {
            status = SecItemUpdate(query, changes);
            CFRelease(changes);
        }
    }
    CFRelease(query);
    volatile UInt8 *buffer = CFDataGetMutableBytePtr(data);
    for (CFIndex i = 0; i < length; i++) buffer[i] = 0;
    CFRelease(data);
    return status;
}

static OSStatus chapp_discord_keychain_delete(CFStringRef account) {
    CFMutableDictionaryRef query = chapp_discord_keychain_query(account);
    if (query == NULL) return errSecAllocate;
    OSStatus status = SecItemDelete(query);
    CFRelease(query);
    return status;
}
*/
import "C"

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"unsafe"
)

// keychain names a profile's item in the local macOS Keychain. The Go engine
// is ad-hoc signed, so SecItem uses the file-based Keychain with macOS ACLs.
type keychain string

func (k keychain) account() (C.CFStringRef, error) {
	if k == "" {
		return 0, errors.New("Discord Keychain profile is missing")
	}
	directory, err := filepath.Abs(string(k))
	if err != nil {
		return 0, errors.New("could not resolve Discord Keychain profile")
	}
	digest := sha256.Sum256([]byte(directory))
	name := hex.EncodeToString(digest[:])
	account := C.CFStringCreateWithBytes(0, (*C.UInt8)(unsafe.Pointer(unsafe.StringData(name))), C.CFIndex(len(name)), C.kCFStringEncodingUTF8, 0)
	if account == 0 {
		return 0, errors.New("could not prepare Discord Keychain profile")
	}
	return account, nil
}

func (k keychain) Load() (string, error) {
	account, err := k.account()
	if err != nil {
		return "", err
	}
	defer C.CFRelease(C.CFTypeRef(account))
	var value C.CFTypeRef
	status := C.chapp_discord_keychain_load(account, &value)
	if status == C.errSecItemNotFound {
		return "", nil
	}
	if status != C.errSecSuccess {
		return "", fmt.Errorf("could not read Discord token from Keychain (status %d)", status)
	}
	if value == 0 {
		return "", errors.New("invalid Discord Keychain item")
	}
	defer C.CFRelease(value)
	if C.CFGetTypeID(value) != C.CFDataGetTypeID() {
		return "", errors.New("invalid Discord Keychain item")
	}
	data := C.CFDataRef(value)
	length := C.CFDataGetLength(data)
	if length <= 0 || length > 1024 {
		return "", errors.New("invalid Discord Keychain item")
	}
	return C.GoStringN((*C.char)(unsafe.Pointer(C.CFDataGetBytePtr(data))), C.int(length)), nil
}

func (k keychain) Save(token string) error {
	if token == "" || len(token) > 1024 {
		return errors.New("invalid Discord Keychain token length")
	}
	account, err := k.account()
	if err != nil {
		return err
	}
	defer C.CFRelease(C.CFTypeRef(account))
	status := C.chapp_discord_keychain_save(account, (*C.UInt8)(unsafe.Pointer(unsafe.StringData(token))), C.CFIndex(len(token)))
	if status != C.errSecSuccess {
		return fmt.Errorf("could not store Discord token in Keychain (status %d)", status)
	}
	return nil
}

func (k keychain) Delete() error {
	account, err := k.account()
	if err != nil {
		return err
	}
	defer C.CFRelease(C.CFTypeRef(account))
	status := C.chapp_discord_keychain_delete(account)
	if status != C.errSecSuccess && status != C.errSecItemNotFound {
		return fmt.Errorf("could not remove Discord token from Keychain (status %d)", status)
	}
	return nil
}
