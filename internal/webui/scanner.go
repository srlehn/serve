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
}

func QRScannerBackend() ScannerBackend {
	return ScannerBackend{
		ID:            `qr`,
		IconID:        `action-icon-qr`,
		WorkerURL:     `/qrworker.js`,
		DialogTitle:   `receive QR stream`,
		IdlePrompt:    `point the camera at the QR codes`,
		TransferLabel: `QR`,
	}
}

func JABScannerBackend() ScannerBackend {
	return ScannerBackend{
		ID:            `jab`,
		IconID:        `action-icon-jab`,
		WorkerURL:     `/jabworker.js`,
		DialogTitle:   `receive JAB Code stream`,
		IdlePrompt:    `point the camera at the JAB Code stream`,
		TransferLabel: `JAB Code`,
	}
}
