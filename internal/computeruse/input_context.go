package computeruse

// WindowFocus identifies a window without recording its title or contents.
type WindowFocus struct {
	Window  uintptr `json:"window"`
	PID     uint32  `json:"pid"`
	Process string  `json:"process"`
}

type InputContext struct {
	Before WindowFocus `json:"foreground_before"`
	After  WindowFocus `json:"foreground_after"`
	X      int         `json:"desktop_x"`
	Y      int         `json:"desktop_y"`
}
