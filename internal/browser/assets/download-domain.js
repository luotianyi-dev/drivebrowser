(() => {
  const container = document.querySelector('[data-download-domain]');
  if (!container) {
    return;
  }
  const trigger = container.querySelector('[data-download-domain-trigger]');
  const current = container.querySelector('[data-download-domain-current]');
  const menu = container.querySelector('[data-download-domain-menu]');
  const options = Array.from(container.querySelectorAll('[data-download-domain-option]'));
  if (!trigger || !current || !menu || options.length === 0) {
    return;
  }

  const cookieName = 'drivebrowser_download_domain';
  const fileLinks = Array.from(
    document.querySelectorAll('tr[data-entry]:not([data-type="folder"]) a.item[data-href], a.checksum-title[data-href]'),
  );

  const setOpen = (open) => {
    menu.hidden = !open;
    trigger.setAttribute('aria-expanded', open ? 'true' : 'false');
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

  const selectOption = (selected) => {
    const value = selected.dataset.downloadDomainOption || '';
    const prefix = selected.dataset.prefix || '';
    const labelEl = selected.querySelector('.dropdown-option-label');
    current.textContent = labelEl ? labelEl.textContent : value;

    for (const option of options) {
      const isSelected = option === selected;
      option.setAttribute('aria-selected', isSelected ? 'true' : 'false');
      const check = option.querySelector('.dropdown-check');
      if (check) {
        check.hidden = !isSelected;
      }
    }

    for (const link of fileLinks) {
      const original = link.dataset.href;
      if (original) {
        link.setAttribute('href', prefix + original);
      }
    }

    persistSelection(value);
    setOpen(false);
  };

  container.hidden = false;

  trigger.addEventListener('click', () => {
    setOpen(menu.hidden);
  });

  for (const option of options) {
    option.addEventListener('click', () => {
      selectOption(option);
    });
  }

  document.addEventListener('click', (event) => {
    if (!menu.hidden && !container.contains(event.target)) {
      setOpen(false);
    }
  });

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && !menu.hidden) {
      setOpen(false);
      trigger.focus();
    }
  });
})();
