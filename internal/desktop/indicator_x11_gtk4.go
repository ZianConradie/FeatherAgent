//go:build linux && cgo && !gtk3

package desktop

/*
#cgo pkg-config: gtk4-x11 x11
#include <gtk/gtk.h>
#include <gdk/x11/gdkx.h>

unsigned long feather_indicator_x11_window_id(void *nativeWindow) {
	if (!nativeWindow) return 0;
	GtkWidget *widget = GTK_WIDGET(nativeWindow);
	if (!gtk_widget_get_realized(widget)) gtk_widget_realize(widget);
	GtkNative *native = gtk_widget_get_native(widget);
	if (!native) return 0;
	GdkSurface *surface = gtk_native_get_surface(native);
	if (!surface) return 0;
	GdkDisplay *display = gdk_surface_get_display(surface);
	if (!display || !GDK_IS_X11_DISPLAY(display)) return 0;
	return (unsigned long) gdk_x11_surface_get_xid(surface);
}
void feather_indicator_set_window_nonactivating(void *nativeWindow) {
	if (!nativeWindow) return;
	gtk_widget_set_focusable(GTK_WIDGET(nativeWindow), FALSE);
}
*/
import "C"
import (
	"errors"
	"unsafe"
)

func nativeX11WindowID(native unsafe.Pointer) uint32 {
	return uint32(C.feather_indicator_x11_window_id(native))
}

func nativeX11SetWindowNonActivating(native unsafe.Pointer) error {
	if nativeX11WindowID(native) == 0 {
		return errors.New("Wails window is not backed by an X11 display")
	}
	C.feather_indicator_set_window_nonactivating(native)
	return nil
}
