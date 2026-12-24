/* frame store: when the server runs with --store-frames, captured
   frames are posted as raw RGBA and written server-side as
   lossless PNGs, so a failing field scan leaves the exact
   decoder input behind. Uploads are serialized so frames arrive
   in capture order, and buffered frames keep draining after the
   camera closes. The buffer absorbs the gap between capture
   rate and phone uplink up to a byte budget; an unbounded queue
   grew the tab until iOS killed it in the field. Frames beyond
   the budget are skipped and counted, visible as seq gaps in
   the metadata. The pixels are copied at capture time because
   the original buffer is later transferred to the decoder
   worker. */
const storeBufferLimit = 128 * 1024 * 1024;
let storeQueue = Promise.resolve();
let storeBuffered = 0; /* bytes waiting to upload or uploading */
let storeSeq = 0;
let storeDropped = 0;
function storeFrame(img) {
    if (!developerMode) return;
    storeSeq++;
    if (storeBuffered + img.data.length > storeBufferLimit) {
        storeDropped++;
        return;
    }
    const pixels = img.data.slice(0);
    storeBuffered += pixels.length;
    const params = new URLSearchParams({
        w: img.width, h: img.height,
        vw: video.videoWidth, vh: video.videoHeight,
        zoom: camZoom.toFixed(2), crop: cropZoom.toFixed(2),
        backend: scannerBackend.id, t: Date.now(),
        seq: storeSeq, dropped: storeDropped,
    });
    storeQueue = storeQueue.then(() => fetch(frameStoreURL + '?' + params, {
        method: 'POST',
        headers: { 'Content-Type': 'application/octet-stream' },
        body: pixels,
    })).then(r => {
        if (r && !r.ok) qlog('frame store upload rejected status=' + r.status);
    }, err => {
        /* a suspended tab (background, locked phone) kills
           in-flight uploads; name the loss instead of hiding it */
        qlog('frame store upload failed ' + (err && err.message || err));
    }).finally(() => {
        storeBuffered -= pixels.length;
        /* after the camera closed, an empty buffer means it is
           safe to leave the page or lock the phone */
        if (storeBuffered === 0 && !scanning) {
            qlog('frame store drained seq=' + storeSeq + ' dropped=' + storeDropped);
        }
    });
}
