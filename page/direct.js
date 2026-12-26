if (directSender) {
    // the selected entries of a folder are a part of what is sent
    directSender.href = location.pathname + '?' + new URLSearchParams(directQuery.getAll('file').map(name => ['file', name]));
    if (directSender.dataset.transportId === 'qr') {
        qrECC.value = directQuery.get('ecc') || '';
        qrFPS.value = Number(directQuery.get('fps')) || '';
        qrName.checked = directQuery.get('name') !== '0';
    } else if (directSender.dataset.transportId === 'jab') {
        jabColors.value = Number(directQuery.get('colors')) || '';
        jabECC.value = Number(directQuery.get('ecc')) || '';
        jabModule.value = Number(directQuery.get('module')) || '';
        jabFPS.value = Number(directQuery.get('fps')) || '';
        jabQuiet.checked = directQuery.get('quiet') === '1';
        jabName.checked = directQuery.get('name') !== '0';
        if (directQuery.has('version') && directQuery.get('version')) {
            jabLayout.add(new Option('version ' + Number(directQuery.get('version')), 'version'));
            jabLayout.value = 'version';
        } else if (directQuery.get('single') === '1') {
            jabLayout.value = 'symbol';
        }
    }
    openSender(directSender);
}
