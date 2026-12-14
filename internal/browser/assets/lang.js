(() => {
  const switcher = document.querySelector('[data-lang-switcher]');
  if (!switcher) {
    return;
  }
  const select = switcher.querySelector('select');
  if (!select) {
    return;
  }

  const cookieName = 'drivebrowser_lang';
  switcher.hidden = false;
  select.addEventListener('change', () => {
    const parts = [
      `${cookieName}=${encodeURIComponent(select.value)}`,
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
})();
