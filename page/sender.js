const qrDialog = document.querySelector('.qr-dialog');
const stream = qrDialog.querySelector('canvas');
const streamContext = stream.getContext('2d', {alpha: false});
const caption = qrDialog.querySelector('.qr-caption');
const qrStatus = qrDialog.querySelector('.qr-status');
const directSender = qrDialog.querySelector('#directSender');
const directQuery = directSender ? new URLSearchParams(location.search) : null;
const senderOptions = () => developerMode || !!directSender;
const qrOptions = qrDialog.querySelector('#qrOptions');
const qrECC = qrDialog.querySelector('#qrECC');
const qrFPS = qrDialog.querySelector('#qrFPS');
const jabOptions = qrDialog.querySelector('#jabOptions');
const jabColors = qrDialog.querySelector('#jabColors');
const jabFPS = qrDialog.querySelector('#jabFPS');
const jabECC = qrDialog.querySelector('#jabECC');
const jabLayout = qrDialog.querySelector('#jabLayout');
const jabModule = qrDialog.querySelector('#jabModule');
const jabQuiet = qrDialog.querySelector('#jabQuiet');
const qrName = qrDialog.querySelector('#qrName');
const jabName = qrDialog.querySelector('#jabName');
// What a calibration found: colors, px, ecc and rate. It takes the place of the
// defaults alone, so that a setting which the user chose stays.
let tuned = {};
const defaultJABColors = () => tuned.colors || 8;
const defaultJABECC = () => tuned.ecc || defaultECC[jabColorCount()];
if (jabColors) {
    const [fallback, ...counts] = jabColors.options;
    jabColors.replaceChildren(fallback, ...counts.reverse());
    jabColors.value = '';
}
// An empty or out-of-range entry keeps the sender's default rate. The
// field steps by whole numbers, but a typed rate down to the sender's
// 0.1 counts too, so its step and min validity are not consulted.
function senderRate(field) {
    const fps = Number(field?.value);
    return fps >= 0.1 && fps <= 60 ? fps : 0;
}
// A mouse sends one wheel event for a notch, a touchpad many small
// ones, for a pinch as well. step gets 1 for a notch's worth upwards
// and -1 downwards. While active is false the browser keeps the wheel.
function onWheelStep(target, step, active = () => true) {
    const notch = 45;
    let travel = 0;
    target.addEventListener('wheel', e => {
        if (!e.deltaY || !active()) return;
        e.preventDefault();
        if (travel * e.deltaY < 0) travel = 0;
        travel += e.deltaY;
        if (Math.abs(travel) < notch) return;
        step(travel < 0 ? 1 : -1);
        travel = 0;
    }, { passive: false });
}
// onPinch calls start when a second finger is down and then change
// with the factor by which their distance grew since the last call.
// The target needs touch-action: none. The result drops the fingers.
function onPinch(target, change, start = () => {}) {
    const pointers = new Map();
    let span = 0;
    function currentSpan() {
        const [a, b] = [...pointers.values()];
        return Math.hypot(a[0] - b[0], a[1] - b[1]);
    }
    function clear() {
        pointers.clear();
        span = 0;
    }
    target.addEventListener('pointerdown', e => {
        if (e.pointerType === 'mouse') return;
        pointers.set(e.pointerId, [e.clientX, e.clientY]);
        if (pointers.size !== 2) return;
        span = currentSpan();
        start();
    });
    target.addEventListener('pointermove', e => {
        if (!pointers.has(e.pointerId)) return;
        pointers.set(e.pointerId, [e.clientX, e.clientY]);
        if (pointers.size !== 2) return;
        const next = currentSpan();
        if (span > 0 && next > 0) change(next / span);
        span = next;
    });
    for (const type of ['pointerup', 'pointercancel']) {
        target.addEventListener(type, e => {
            pointers.delete(e.pointerId);
            span = 0;
        });
    }
    return clear;
}
// Settings that change step by step take effect once they rest.
const settleDelay = 400;
let settleTimer;
function settle(control) {
    clearTimeout(settleTimer);
    settleTimer = setTimeout(() => control.dispatchEvent(new Event('change')), settleDelay);
}
// An empty number field stands for a default, and steps from current,
// the value in use. Browsers step it from its minimum instead.
function steppedField(field, current, step) {
    onWheelStep(field, step, () => !field.disabled);
    field.addEventListener('keydown', e => {
        if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return;
        e.preventDefault();
        step(e.key === 'ArrowUp' ? 1 : -1);
    });
    // The field's own buttons step after mousedown and are not told
    // apart from its text, so any press fills in the value to step
    // from, and the release empties the field if nothing stepped.
    let filled = false;
    field.addEventListener('mousedown', e => {
        if (e.button !== 0 || field.value || field.validity.badInput) return;
        field.value = current();
        filled = true;
    });
    field.addEventListener('input', () => { filled = false; });
    window.addEventListener('mouseup', () => {
        if (filled) field.value = '';
        filled = false;
    });
}
if (jabModule) {
    steppedField(jabModule, () => jabModulePx(), direction => setModule(jabModulePx() + direction));
    // the field shows the size in use
    jabModule.addEventListener('change', () => { if (jabModule.value) jabModule.value = jabModulePx(); });
}
const defaultQRRate = 2;
// The rate that serve steers a stream to, where it does and tells.
let steeredRate = 0;
const defaultJABRate = () => steeredRate || tuned.rate || defaultFPS[jabDocked() ? 'docked' : 'single'][jabColorCount()];
function nameDefaultRate() {
    jabFPS.placeholder = 'default (' + defaultJABRate() + ')';
}
function steppedRate(field, current) {
    steppedField(field, current, direction => {
        const rate = senderRate(field) || current();
        const next = direction > 0 ? Math.min(60, Math.floor(rate) + 1) : Math.max(Math.min(rate, 1), Math.ceil(rate) - 1);
        if (next === rate) return;
        field.value = next;
        field.dispatchEvent(new Event('change'));
    });
}
steppedRate(qrFPS, () => defaultQRRate);
if (jabFPS) steppedRate(jabFPS, defaultJABRate);
// A browser keeps the wheel to itself in the list of a dropdown, so a
// mouse opens this one instead. As a separate top-layer modal it owns
// the entire gesture that dismisses it. Touch and the keyboard open the
// browser's.
const optionPicker = document.querySelector('#optionPicker');
let picking;
function closePicker() {
    if (optionPicker.open) optionPicker.close();
}
function positionPicker() {
    if (!optionPicker.open) return;
    const anchor = picking.getBoundingClientRect();
    optionPicker.style.minWidth = anchor.width + 'px';
    const popup = optionPicker.getBoundingClientRect();
    const gap = 4;
    const above = anchor.top - popup.height - gap;
    const below = anchor.bottom + gap;
    const y = above >= gap || anchor.top > window.innerHeight - anchor.bottom ? above : below;
    optionPicker.style.left = Math.max(gap, Math.min(anchor.right - popup.width, window.innerWidth - popup.width - gap)) + 'px';
    optionPicker.style.top = Math.max(gap, Math.min(y, window.innerHeight - popup.height - gap)) + 'px';
}
function showPicked() {
    [...optionPicker.children].forEach((choice, i) => choice.setAttribute('aria-pressed', String(i === picking.selectedIndex)));
    optionPicker.children[picking.selectedIndex].focus();
}
function openPicker(dropdown) {
    nameDefaults();
    picking = dropdown;
    optionPicker.setAttribute('aria-label', dropdown.labels[0].textContent);
    optionPicker.replaceChildren(...[...dropdown.options].map((option, i) => {
        const choice = document.createElement('button');
        choice.type = 'button';
        choice.textContent = option.textContent;
        if (!option.value) choice.classList.add('default-option');
        choice.addEventListener('click', () => {
            closePicker();
            if (i === dropdown.selectedIndex) return;
            clearTimeout(settleTimer);
            dropdown.selectedIndex = i;
            dropdown.dispatchEvent(new Event('change'));
        });
        return choice;
    }));
    optionPicker.showModal();
    positionPicker();
    showPicked();
}
// The numeric lists put higher values above lower ones. A wheel
// step from a default uses the value in effect.
function stepDropdown(dropdown, direction) {
    const first = dropdown.options[0].value === '' ? 1 : 0;
    let current = dropdown.selectedIndex;
    if (first && !dropdown.value) {
        const fallback = dropdown === qrECC ? 'Q' :
            String(dropdown === jabColors ? defaultJABColors() : defaultJABECC());
        current = [...dropdown.options].findIndex(option => option.value === fallback);
    }
    const next = current - direction;
    if (next < first || next >= dropdown.length) return;
    dropdown.selectedIndex = next;
    if (optionPicker.open) showPicked();
    settle(dropdown);
}
for (const dropdown of [qrECC, jabColors, jabECC, jabLayout]) {
    if (!dropdown) continue;
    let mouse = false;
    dropdown.addEventListener('pointerdown', e => { mouse = e.pointerType === 'mouse'; });
    dropdown.addEventListener('mousedown', e => {
        if (!mouse || e.button !== 0) return;
        e.preventDefault();
        dropdown.focus();
        openPicker(dropdown);
    });
    onWheelStep(dropdown, direction => stepDropdown(dropdown, direction));
}
onWheelStep(optionPicker, direction => stepDropdown(picking, direction));
dismissOnBackdrop(optionPicker);
optionPicker.addEventListener('keydown', e => {
    const choices = [...optionPicker.children], index = choices.indexOf(document.activeElement);
    let next;
    switch (e.key) {
    case 'ArrowDown': next = (index + 1) % choices.length; break;
    case 'ArrowUp': next = index < 0 ? choices.length - 1 : (index + choices.length - 1) % choices.length; break;
    case 'Home': next = 0; break;
    case 'End': next = choices.length - 1; break;
    default: return;
    }
    e.preventDefault();
    choices[next].focus();
});
window.addEventListener('resize', positionPicker);
const senderFullscreen = document.querySelector('#senderFullscreen');
const senderStage = qrDialog.querySelector('.qr-stage');
const senderTitle = document.querySelector('#senderTitle');
const senderItems = document.querySelector('.sender-items');
// The names of what is sent together, which the caption only counts.
function showItems(names) {
    senderItems.hidden = names.length < 2;
    senderItems.replaceChildren(...(senderItems.hidden ? [] : names).map(name => {
        const item = document.createElement('li');
        item.textContent = name;
        return item;
    }));
}
document.querySelector('#closeSenderButton').addEventListener('click', closeSender);
// In fullscreen the code has the screen to itself. A browser that does
// not let pages go fullscreen, as on iPhones, fills its window with it.
const codeOnly = () => qrDialog.classList.contains('code-only');
async function setFullscreen(on) {
    qrDialog.classList.toggle('code-only', on);
    try {
        if (on) await document.documentElement.requestFullscreen();
        // It may have been left while the browser was still entering.
        if (!codeOnly() && document.fullscreenElement) await document.exitFullscreen();
    } catch {}
}
senderFullscreen.addEventListener('click', () => setFullscreen(true));
senderStage.addEventListener('click', () => setFullscreen(!codeOnly()));
document.addEventListener('fullscreenchange', () => { if (!document.fullscreenElement) qrDialog.classList.remove('code-only'); });
qrDialog.addEventListener('cancel', e => {
    e.preventDefault();
    if (codeOnly()) setFullscreen(false);
    else closeSender();
});
// A phone would turn its screen off in the middle of a file. The browser
// drops the lock whenever the page is hidden, and has none for a page that
// came without HTTPS.
let screenLock;
async function keepScreenOn() {
    if (!qrDialog.open || document.hidden) return;
    try {
        screenLock = await navigator.wakeLock.request('screen');
        if (!qrDialog.open) screenLock.release();
    } catch {}
}
document.addEventListener('visibilitychange', keepScreenOn);
let activeBarcodeLink;
let qrPrepareTimer;
// The canvas has one pixel for each module of the code, and a single
// one while there is none.
function qrFrameShown() {
    return stream.width > 1;
}
function clearCode() {
    stream.width = stream.height = 1;
    stream.style.visibility = 'hidden';
    lastFit = '';
}
// drawCode draws a code of internal/modulestream. A file that one symbol
// completes comes as one still code.
let stillCode = false;
// One code has no rate, and its receiver gets the name with the file. The
// settings stay in their places, as the code would change with the stage.
function setStill(still) {
    stillCode = still;
    for (const field of [qrFPS, qrName, jabFPS, jabName]) if (field) field.disabled = still;
}
function drawCode(width, height, still, code) {
    const colors = code[0] + 1;
    const rgba = new Uint8Array(4 * colors).fill(255);
    for (let i = 0; i < colors; i++) rgba.set(code.subarray(1 + 3 * i, 4 + 3 * i), 4 * i);
    const palette = new Uint32Array(rgba.buffer);
    const image = streamContext.createImageData(width, height);
    const pixels = new Uint32Array(image.data.buffer);
    for (let i = 0, at = 1 + 3 * colors; i < pixels.length; i++) pixels[i] = palette[code[at + i]];
    // a new size empties the canvas, also where it is the old one
    if (stream.width !== width || stream.height !== height) {
        stream.width = width;
        stream.height = height;
    }
    streamContext.putImageData(image, 0, 0);
    setStill(still);
    frameReady();
}
// Fit a whole number of physical pixels per module, including the quiet zone.
// Recompute only on first frame, geometry changes or stage resize.
let lastFit = '';
function fitFrame() {
    if (!qrDialog.open || !activeBarcodeLink || !qrFrameShown()) return false;
    const rect = senderStage.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    const modulesX = stream.width, modulesY = stream.height;
    const fixedScale = directSender && jabShown() && jabModule.value ? jabModulePx() : 0;
    // a still code is shown as large as it fits
    const limit = fixedScale || (jabShown() && !stillCode ? jabModulePx() : Infinity);
    const key = [rect.x, rect.y, rect.width, rect.height, dpr, modulesX, modulesY, limit].join('/');
    if (key === lastFit) return true;
    const left = Math.ceil(rect.left * dpr), top = Math.ceil(rect.top * dpr);
    const width = Math.floor(rect.right * dpr) - left;
    const height = Math.floor(rect.bottom * dpr) - top;
    const scale = Math.floor(Math.min(width / modulesX, height / modulesY, limit));
    if (scale < 1 || (fixedScale && scale < fixedScale)) {
        lastFit = '';
        stream.style.visibility = 'hidden';
        qrStatus.textContent = fixedScale ? 'The code does not fit at this module size. Try fullscreen.' : 'Window too small to display the code.';
        qrStatus.hidden = false;
        return false;
    }
    const w = modulesX * scale, h = modulesY * scale;
    const x = (left + Math.floor((width - w) / 2)) / dpr - rect.left;
    const y = (top + Math.floor((height - h) / 2)) / dpr - rect.top;
    stream.style.width = modulesX + 'px';
    stream.style.height = modulesY + 'px';
    stream.style.transform = 'translate(' + x + 'px,' + y + 'px) scale(' + scale / dpr + ')';
    stream.style.visibility = 'visible';
    lastFit = key;
    return true;
}
function frameReady() {
    if (fitFrame()) stopQrPreparing();
}
// A JAB code is laid out for the stage it is shown on. The module
// size counts pixels of the screen. Its default depends on the color
// count and not on the window: a smaller one holds fewer modules, as
// smaller modules would be harder to read. The defaults are rough and
// meant to be tuned.
const defaultModuleSizes = {4: 6, 8: 6, 16: 7, 32: 8, 64: 9, 128: 11, 256: 12};
const smallestSymbol = 21;
// jabDocked tells whether the code on the stage has more than one symbol, for
// which a side has to hold three.
function jabDocked() {
    const {area, single} = jabGeometry();
    return Boolean(area) && !single && Math.max(...area) >= 3 * smallestSymbol;
}
// quietZone returns the modules the white margin takes of each side of
// the stage, half of them at each edge.
function quietZone() {
    return senderOptions() && jabQuiet.checked ? 4 : 0;
}
function jabColorCount() {
    return (senderOptions() && Number(jabColors?.value)) || defaultJABColors();
}
function stagePixels() {
    const rect = senderStage.getBoundingClientRect();
    const dpr = window.devicePixelRatio || 1;
    // fitFrame loses up to a pixel at each edge to its rounding
    return [rect.width * dpr - 2, rect.height * dpr - 2];
}
// standardModulePx scales the size up on a screen with finer pixels, and
// not down on a page that is zoomed out.
function standardModulePx(colors) {
    return Math.round(defaultModuleSizes[colors] * Math.max(1, window.devicePixelRatio || 1));
}
function defaultModulePx() {
    return Math.min(tuned.px || standardModulePx(jabColorCount()), largestModulePx());
}
function largestModulePx() {
    return Math.max(1, Math.floor(Math.min(...stagePixels()) / (smallestSymbol + quietZone())));
}
// moduleRange returns the least and the largest size to choose, which
// always include the default. A direct link can name a smaller size, and
// one that needs a larger window.
function moduleRange() {
    const px = defaultModulePx(), largest = Math.max(20, px);
    if (directSender) return [1, largest];
    return [Math.min(5, px), Math.min(largest, largestModulePx())];
}
// An empty entry stands for the default, and one out of range for the
// nearest size in it.
function jabModulePx() {
    const px = Math.round(Number(jabModule.value)), [least, largest] = moduleRange();
    return px ? Math.max(least, Math.min(px, largest)) : defaultModulePx();
}
// The wheel and a pinch on the code change the setting as well, within
// its range, and a middle click returns to the default. They work
// without developer mode, which only shows the setting.
const jabShown = () => !!activeBarcodeLink && activeBarcodeLink.dataset.transportId === 'jab';
function setModule(px) {
    const [least, largest] = moduleRange();
    const value = px === null ? '' : String(Math.max(least, Math.min(px, largest)));
    if (value === jabModule.value || (!jabModule.value && value === String(defaultModulePx()))) return;
    jabModule.value = value;
    fitFrame();
    settle(jabModule);
}
onWheelStep(senderStage, direction => setModule(jabModulePx() + direction), jabShown);
let pinchedPx = 0;
const endSenderPinch = onPinch(senderStage, factor => {
    if (!jabShown()) return;
    pinchedPx *= factor;
    setModule(Math.round(pinchedPx));
}, () => { if (jabShown()) pinchedPx = jabModulePx(); });
// Some browsers start scrolling on a middle press.
senderStage.addEventListener('mousedown', e => { if (e.button === 1 && jabShown()) e.preventDefault(); });
senderStage.addEventListener('auxclick', e => { if (e.button === 1 && jabShown()) setModule(null); });
// jabGeometry returns the area in modules that the code fills, with
// docked symbols or a single one, or nothing where no symbol fits.
function jabGeometry() {
    if (directSender && jabLayout.value === 'version') return {version: directQuery.get('version')};
    const fixedArea = directQuery?.get('area');
    const modules = fixedArea ? fixedArea.split('x').map(Number) :
        stagePixels().map(side => Math.floor(side / jabModulePx()) - quietZone());
    if (fixedArea) return {area: modules, single: jabLayout.value === 'symbol'};
    if (Math.min(...modules) < smallestSymbol) return {};
    return senderOptions() && jabLayout.value === 'symbol' ? {area: modules, single: true} : {area: modules};
}
// A code is laid out again once the window has kept a new size for a
// moment. Before the first code it waits for that code, as another start
// would compress the file all over again.
let shownGeometry = '', relayoutJAB = () => {}, stageTimer;
function nameDefaults() {
    if (!jabModule) return;
    jabModule.placeholder = 'default (' + defaultModulePx() + ')';
    [jabModule.min, jabModule.max] = moduleRange();
    if (jabColors) jabColors.options[0].textContent = 'default (' + defaultJABColors() + ')';
    jabECC.options[0].textContent = 'default (' + defaultJABECC() + ')';
    nameDefaultRate();
}
function takeGeometry() {
    nameDefaults();
    const geometry = jabGeometry();
    shownGeometry = JSON.stringify(geometry);
    return geometry;
}
function followStage() {
    nameDefaults();
    clearTimeout(stageTimer);
    stageTimer = setTimeout(() => {
        if (!shownGeometry || !qrDialog.open) return;
        if (!qrFrameShown()) followStage();
        else if (JSON.stringify(jabGeometry()) !== shownGeometry) relayoutJAB();
    }, settleDelay);
}
if (window.ResizeObserver) new ResizeObserver(followStage).observe(senderStage);
if (window.ResizeObserver) new ResizeObserver(frameReady).observe(senderStage);
window.addEventListener('resize', frameReady);
// A folder or a large file is compressed before its first code, and the stage
// says so. Most files are ready before one could read that, and the text would
// only flash.
function showPreparing() {
    stopQrPreparing();
    qrPrepareTimer = setTimeout(() => {
        if (qrFrameShown()) return;
        qrStatus.textContent = 'Compressing ' + caption.textContent + ' ...';
        qrStatus.hidden = false;
    }, 400);
}
function stopQrPreparing() {
    clearTimeout(qrPrepareTimer);
    qrStatus.hidden = true;
    qrStatus.textContent = '';
}
function senderFailed(message) {
    stopQrPreparing();
    clearCode();
    shownGeometry = '';
    qrStatus.textContent = message;
    qrStatus.hidden = false;
}
// The sender fills the viewport, so it has no backdrop to dismiss on.
function closeSender() {
    closePicker();
    stopSending();
    stopQrPreparing();
    endSenderPinch();
    activeBarcodeLink = null;
    clearCode();
    setStill(false);
    setFullscreen(false);
    qrOptions.hidden = true;
    if (jabOptions) jabOptions.hidden = true;
    qrDialog.close();
    screenLock?.release();
    if (directSender) location.assign('/');
}
