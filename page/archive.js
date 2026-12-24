const archiveNotices = document.querySelector('#archiveNotices');
function newArchiveToken() {
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    return Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
}
function archiveNotice(link, name) {
    const notice = document.createElement('div');
    notice.className = 'archive-notice';
    const message = document.createElement('span');
    message.setAttribute('role', 'status');
    const dismiss = document.createElement('button');
    dismiss.type = 'button';
    dismiss.className = 'close';
    dismiss.textContent = '\u00d7';
    dismiss.title = 'Dismiss notification';
    dismiss.setAttribute('aria-label', dismiss.title);
    dismiss.hidden = true;
    dismiss.addEventListener('click', () => {
        link.focus();
        notice.remove();
    });
    notice.append(message, dismiss);
    archiveNotices.append(notice);
    message.textContent = 'Archiving ' + name;
    return {
        update(text) { if (message.textContent !== text) message.textContent = text; },
        problem(text) {
            message.textContent = text;
            dismiss.hidden = false;
        },
        complete() { notice.remove(); },
    };
}
async function pollArchiveStatus(token, name, notice, missingAttempts = 0) {
    let response, result;
    try {
        response = await fetch('/.serve/archive-status?status=' + encodeURIComponent(token), {
            cache: 'no-store',
        });
        if (response.ok && response.status !== 202) result = await response.json();
    } catch {
        if (missingAttempts < 20) {
            notice.update('Waiting for archive status: ' + name);
            setTimeout(() => pollArchiveStatus(token, name, notice, missingAttempts + 1), 1000);
        } else {
            notice.problem('Archive status unavailable for ' + name);
        }
        return;
    }
    if (response.status === 404) {
        if (missingAttempts < 20) {
            setTimeout(() => pollArchiveStatus(token, name, notice, missingAttempts + 1), 500);
        } else {
            notice.problem('Archive status unavailable for ' + name);
        }
        return;
    }
    if (response.status === 202) {
        notice.update('Archiving ' + name);
        setTimeout(() => pollArchiveStatus(token, name, notice), 750);
        return;
    }
    if (!response.ok || !result) {
        notice.problem('Archive status unavailable for ' + name + ' (' + response.status + ')');
        return;
    }
    const filename = result.filename || name;
    if (result.error) {
        notice.problem('Archive failed for ' + name + ': ' + result.error);
    } else if (result.warnings) {
        const message = filename + ' completed with ' + result.warnings + ' warning' + (result.warnings === 1 ? '' : 's');
        notice.problem(message + '; see the error report inside the archive');
    } else {
        notice.complete();
    }
}
for (const link of document.querySelectorAll('.archive-download')) {
    link.addEventListener('click', e => {
        e.preventDefault();
        const token = newArchiveToken();
        const target = new URL(link.href);
        target.searchParams.set('status', token);
        const download = document.createElement('a');
        download.href = target;
        download.download = '';
        document.body.append(download);
        download.click();
        download.remove();
        const name = link.getAttribute('aria-label').replace(/^download /, '').replace(/ as a compressed Unix archive$/, '');
        pollArchiveStatus(token, name, archiveNotice(link, name));
    });
}
