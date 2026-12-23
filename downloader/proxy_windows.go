//go:build windows

package main

import (
	"net/url"
	"strings"
	"syscall"
	"unsafe"
)

var (
	modAdvapi32       = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValW  = modAdvapi32.NewProc("RegQueryValueExW")
	procRegCloseKey   = modAdvapi32.NewProc("RegCloseKey")
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = uintptr(0x0001)
)

// detectWindowsSystemProxy reads IE/WinINET proxy settings set by Clash for Windows / v2rayN.
func detectWindowsSystemProxy() string {
	subKey, err := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Internet Settings`)
	if err != nil {
		return ""
	}
	var hKey uintptr
	r0, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		keyQueryValue,
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r0 != 0 {
		return ""
	}
	defer procRegCloseKey.Call(hKey)

	enableName, _ := syscall.UTF16PtrFromString("ProxyEnable")
	var enableVal uint32
	var enableSize uint32 = 4
	var valType uint32
	r1, _, _ := procRegQueryValW.Call(
		hKey,
		uintptr(unsafe.Pointer(enableName)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		uintptr(unsafe.Pointer(&enableVal)),
		uintptr(unsafe.Pointer(&enableSize)),
	)
	if r1 != 0 || enableVal == 0 {
		return ""
	}

	serverName, _ := syscall.UTF16PtrFromString("ProxyServer")
	var bufSize uint32 = 1024
	buf := make([]uint16, bufSize/2)
	r2, _, _ := procRegQueryValW.Call(
		hKey,
		uintptr(unsafe.Pointer(serverName)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&bufSize)),
	)
	if r2 != 0 {
		return ""
	}
	raw := strings.TrimSpace(syscall.UTF16ToString(buf))
	if raw == "" {
		return ""
	}
	// Format may be "127.0.0.1:7890" or "http=127.0.0.1:7890;https=127.0.0.1:7890"
	if strings.Contains(raw, "=") {
		parts := strings.Split(raw, ";")
		var httpProxy, httpsProxy string
		for _, p := range parts {
			kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(kv[1])
			if k == "https" {
				httpsProxy = v
			} else if k == "http" {
				httpProxy = v
			}
		}
		if httpsProxy != "" {
			raw = httpsProxy
		} else if httpProxy != "" {
			raw = httpProxy
		}
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	if _, err := url.Parse(raw); err != nil {
		return ""
	}
	return raw
}
