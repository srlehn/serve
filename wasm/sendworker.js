// Only used by the standalone page; its loader is embedded by the packer.
const ready = (async () => {
    const go = new Go();
    const r = await self.serveLoadWasm(go.importObject);
    go.run(r.instance).catch(err => postMessage({error: String(err)}));
})();
onmessage = async e => {
    try {
        await ready;
        if (e.data.type === 'prepare') {
            const err = servePrepare(e.data.backend, e.data.name, new Uint8Array(e.data.buffer), e.data);
            if (err) throw new Error(err);
            postMessage({ready: true});
        } else if (e.data.type === 'change') {
            const err = serveChange(e.data);
            if (err) throw new Error(err);
        } else {
            const frame = serveFrame();
            if (typeof frame === 'string') throw new Error(frame);
            // null while the still code drawn last stays
            postMessage({frame}, frame ? [frame.code.buffer] : []);
        }
    } catch (err) {
        postMessage({error: err.message || String(err)});
    }
};
