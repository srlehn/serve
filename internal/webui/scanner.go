package webui

type ScannerBackend struct {
	ID string
	// IconID names the sprite symbol used both for this backend's
	// listing transfer action and for its button in the camera
	// symbology chooser, so the two share one drawing.
	IconID        string
	WorkerURL     string
	DialogTitle   string
	IdlePrompt    string
	TransferLabel string
	// BurstFrames is how many camera frames the page captures in
	// quick succession before decoding them as one sequence. A
	// decoder that accumulates evidence across frames of one symbol
	// (jabcode Stream) needs several captures of the same displayed
	// frame; a single-shot decoder wants 1.
	BurstFrames int
}

func QRScannerBackend(browserLogging bool) ScannerBackend {
	workerURL := `/qrworker.js`
	if browserLogging {
		workerURL += `?log=1`
	}
	return ScannerBackend{
		ID:            `qr`,
		IconID:        `action-icon-qr`,
		WorkerURL:     workerURL,
		DialogTitle:   `receive QR stream`,
		IdlePrompt:    `point the camera at the QR codes`,
		TransferLabel: `QR`,
		BurstFrames:   1,
	}
}

func JABScannerBackend(browserLogging bool) ScannerBackend {
	workerURL := `/jabworker.js`
	if browserLogging {
		workerURL += `?log=1`
	}
	return ScannerBackend{
		ID:            `jab`,
		IconID:        `action-icon-jab`,
		WorkerURL:     workerURL,
		DialogTitle:   `receive JAB Code stream`,
		IdlePrompt:    `point the camera at the JAB Code stream`,
		TransferLabel: `JAB Code`,
		BurstFrames:   4,
	}
}
