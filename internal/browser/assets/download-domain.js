(() => {
  const container = document.querySelector('[data-download-domain]');
  if (!container) {
    return;
  }
  const select = container.querySelector('select');
  if (!select) {
    return;
  }

  const cookieName = 'drivebrowser_download_domain';
  const fileLinks = Array.from(
    document.querySelectorAll('tr[data-entry]:not([data-type="folder"]) a.item[data-href], a.checksum-title[data-href]'),
  );

  const applySelection = () => {
    const selected = select.options[select.selectedIndex];
    if (!selected) {
      return;
    }
    const prefix = selected.dataset.prefix || '';
    for (const link of fileLinks) {
      const original = link.dataset.href;
      if (original) {
        link.setAttribute('href', prefix + original);
      }
    }
  };

  const persistSelection = (value) => {
    const parts = [
      `${cookieName}=${encodeURIComponent(value)}`,
      'Path=/',
      'SameSite=Lax',
      'Max-Age=31536000',
    ];
    if (window.location.protocol === 'https:') {
      parts.push('Secure');
    }
    document.cookie = parts.join('; ');
  };

  container.hidden = false;
  select.addEventListener('change', () => {
    applySelection();
    persistSelection(select.value);
  });
})();
