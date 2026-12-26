// An app that serves this page and reads its codes tells how much of them
// arrives. The page then tries other settings while it sends, and stays with the
// best. A receiver keeps what it has, as the parts are the same in all of them.

// The app's numbers cover the last two seconds, so the page waits longer than
// that before it takes one for a setting.
let readingPause = 2500;

// The calibration of the stream on screen, under way or done, with the best
// setting so far.
let calibration = null;
function stopCalibration() {
    // it may have ended while it tried a worse one
    if (calibration?.best) tuned = calibration.best;
    calibration = null;
}

const chosenRate = () => developerMode && senderRate(jabFPS);
const chosenECC = () => developerMode && Number(jabECC.value);

// neighbors returns the settings to try from one, those that promise most first.
// What the user has chosen stays as it is.
function neighbors(setting) {
    const {colors, px, ecc, rate} = setting, near = [];
    if (!chosenRate() && rate < 30) near.push({...setting, rate: rate + 2.5});
    // the wheel sets the module size without developer mode too
    if (!jabModule.value) {
        if (px > moduleRange()[0]) near.push({...setting, px: px - 1});
        if (px < largestModulePx()) near.push({...setting, px: px + 1});
        if (!developerMode || !jabColors.value) for (const count of [8, 16]) {
            const offered = [...jabColors.options].some(option => option.value === String(count));
            if (offered && count !== colors) near.push({...setting, colors: count, px: standardModulePx(count)});
        }
    }
    if (!chosenECC()) near.push({...setting, ecc: ecc > 1 ? 1 : 3});
    if (!chosenRate() && rate > 10) near.push({...setting, rate: rate - 2.5});
    return near;
}

// calibrate looks for a better setting than state.best and keeps it there.
// measure returns what arrives of the setting that show has put on the screen,
// or null while the phone sees nothing of the file.
//
// Two readings of the same setting differ by more than two good settings do, so
// each one is compared with the best twice, in turns, which also evens out a
// phone that moves meanwhile. A comparison that lacks a reading says nothing.
async function calibrate(state, show, measure) {
    const read = setting => { show(setting); return measure(); };
    const tried = new Set([JSON.stringify(state.best)]), unseen = new Set();
    while (true) {
        const other = neighbors(state.best).find(setting => !tried.has(JSON.stringify(setting)));
        if (!other) break;
        const key = JSON.stringify(other);
        const before = await read(state.best);
        if (before === null) continue;
        const first = await read(other);
        if (first !== null && first < 0.7 * before) {
            tried.add(key);
            continue;
        }
        const second = first === null ? null : await read(other), after = await read(state.best);
        if (after === null) continue;
        if (second === null) {
            // The phone looked away for a moment, or it cannot read the other
            // setting at all. Only another try tells.
            if (unseen.has(key)) tried.add(key);
            unseen.add(key);
            continue;
        }
        tried.add(key);
        if (first + second > 1.05 * (before + after)) state.best = other;
    }
    show(state.best);
}

async function startCalibration(fileID) {
    const mine = calibration = {};
    if (location.protocol === 'file:') return;
    const ask = async () => {
        const answer = await fetch('/reading?file_id=' + fileID, {cache: 'no-store'});
        if (!answer.ok) throw new Error('the app tells nothing');
        return answer.json();
    };
    const name = caption.textContent;
    const tell = text => { if (mine === calibration) caption.textContent = name + text; };
    const show = setting => {
        if (mine !== calibration) return;
        tuned = setting;
        relayoutJAB();
    };
    const measure = async () => {
        let arrives = 0, seen = false;
        for (let i = 0; i < 2; i++) {
            await new Promise(done => setTimeout(done, readingPause));
            if (mine !== calibration) throw new Error('stopped');
            const reading = await ask();
            arrives += (reading.kib_per_s || 0) / 2;
            // frames also counts pictures without any code
            seen ||= reading.whole + reading.partial > 0;
        }
        tell(seen ? ' - trying settings, ' + Math.round(arrives) + ' KiB/s' : '');
        return seen ? arrives : null;
    };
    try {
        await ask();
        mine.best = {colors: jabColorCount(), px: jabModulePx(), ecc: chosenECC() || defaultJABECC(), rate: chosenRate() || defaultJABRate()};
        await calibrate(mine, show, measure);
        mine.done = true;
    } catch (err) {
        // No app, or it is gone: the page goes on with the best setting so far.
        if (mine.best) show(mine.best);
        qlog('calibration ended: ' + err.message);
    }
    tell('');
}
