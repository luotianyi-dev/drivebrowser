(() => {
  const switcher = document.querySelector('[data-lang-switcher]');
  if (!switcher) {
    return;
  }
  const trigger = switcher.querySelector('[data-lang-trigger]');
  const menu = switcher.querySelector('[data-lang-menu]');
  const options = Array.from(switcher.querySelectorAll('[data-lang-option]'));
  if (!trigger || !menu || options.length === 0) {
    return;
  }

  const cookieName = 'drivebrowser_lang';
  const setOpen = (open) => {
    menu.hidden = !open;
    trigger.setAttribute('aria-expanded', open ? 'true' : 'false');
  };

  switcher.hidden = false;

  trigger.addEventListener('click', () => {
    setOpen(menu.hidden);
  });

  for (const option of options) {
    option.addEventListener('click', () => {
      const value = option.dataset.langOption;
      if (!value) {
        return;
      }
      if (option.getAttribute('aria-selected') === 'true') {
        setOpen(false);
        return;
      }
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
      window.location.reload();
    });
  }

  document.addEventListener('click', (event) => {
    if (!menu.hidden && !switcher.contains(event.target)) {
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
