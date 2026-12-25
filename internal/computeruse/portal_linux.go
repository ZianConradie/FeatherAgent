//go:build linux

package computeruse

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"
)

var portalRequestID atomic.Uint64

func portalScreenshot(ctx context.Context) (image.Image, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("connect to desktop portal: %w", err)
	}
	defer conn.Close()
	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)
	iface := "org.freedesktop.portal.Request"
	member := "Response"
	if err = conn.AddMatchSignal(dbus.WithMatchInterface(iface), dbus.WithMatchMember(member)); err != nil {
		return nil, err
	}
	defer conn.RemoveMatchSignal(dbus.WithMatchInterface(iface), dbus.WithMatchMember(member))
	token := fmt.Sprintf("featheragent_%d", portalRequestID.Add(1))
	opts := map[string]dbus.Variant{"handle_token": dbus.MakeVariant(token), "interactive": dbus.MakeVariant(true), "modal": dbus.MakeVariant(true)}
	obj := conn.Object("org.freedesktop.portal.Desktop", dbus.ObjectPath("/org/freedesktop/portal/desktop"))
	var request dbus.ObjectPath
	call := obj.CallWithContext(ctx, "org.freedesktop.portal.Screenshot.Screenshot", 0, "", opts)
	if err = call.Store(&request); err != nil {
		return nil, fmt.Errorf("request desktop screenshot: %w", err)
	}
	for {
		select {
		case <-ctx.Done():
			closeCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			_ = conn.Object("org.freedesktop.portal.Desktop", request).CallWithContext(closeCtx, "org.freedesktop.portal.Request.Close", 0).Err
			cancel()
			return nil, ctx.Err()
		case sig := <-signals:
			if sig == nil || sig.Path != request || len(sig.Body) < 2 {
				continue
			}
			code, ok := sig.Body[0].(uint32)
			if !ok {
				return nil, errors.New("invalid portal response")
			}
			if code != 0 {
				return nil, fmt.Errorf("desktop portal denied screenshot (response %d)", code)
			}
			results, ok := sig.Body[1].(map[string]dbus.Variant)
			if !ok {
				return nil, errors.New("desktop portal returned invalid screenshot result")
			}
			uriVar, ok := results["uri"]
			if !ok {
				return nil, errors.New("desktop portal returned no screenshot URI")
			}
			uri, ok := uriVar.Value().(string)
			if !ok {
				return nil, errors.New("desktop portal returned invalid screenshot URI")
			}
			parsed, err := url.Parse(uri)
			if err != nil || parsed.Scheme != "file" || (parsed.Host != "" && parsed.Host != "localhost") {
				return nil, errors.New("desktop portal returned a non-local screenshot URI")
			}
			path := parsed.Path
			if path == "" || !strings.HasPrefix(path, "/") {
				return nil, errors.New("invalid screenshot file path")
			}
			file, err := os.Open(path)
			if err != nil {
				return nil, err
			}
			img, format, err := image.Decode(file)
			closeErr := file.Close()
			removeErr := os.Remove(path)
			if err != nil {
				return nil, fmt.Errorf("decode portal screenshot (%s): %w", format, err)
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if removeErr != nil {
				return nil, fmt.Errorf("remove temporary portal screenshot: %w", removeErr)
			}
			return img, nil
		}
	}
}

func portalScreenshotAvailable(ctx context.Context) (bool, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false, fmt.Errorf("connect to desktop portal: %w", err)
	}
	defer conn.Close()
	obj := conn.Object("org.freedesktop.portal.Desktop", dbus.ObjectPath("/org/freedesktop/portal/desktop"))
	var xml string
	if err := obj.CallWithContext(ctx, "org.freedesktop.DBus.Introspectable.Introspect", 0).Store(&xml); err != nil {
		return false, err
	}
	if !strings.Contains(xml, "org.freedesktop.portal.Screenshot") {
		return false, errors.New("desktop portal does not advertise screenshot support")
	}
	return true, nil
}
