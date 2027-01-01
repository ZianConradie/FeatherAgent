package desktop

type indicatorOverlay interface {
	show()
	hide()
	update(x, y int, visible, click bool)
	close()
}
