package tray

type Callbacks struct {
	Show          func()
	OpenDownloads func()
	Exit          func()
	StateChanged  func(error)
}
