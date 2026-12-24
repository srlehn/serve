// What the scanner of the served page does and the standalone page cannot.

function decoderWorker(backend) {
    return new Worker(workerScript(new URL(backend.workerURL, document.baseURI)));
}
// offerSecurePage reports whether it dealt with the missing camera.
function offerSecurePage() {
    if (location.protocol === 'https:') return false;
    qlog('camera unavailable on insecure page; redirecting to https');
    if (confirm('Camera access requires HTTPS. Open the secure page?')) location.assign(cameraButton.dataset.httpsUrl);
    return true;
}
