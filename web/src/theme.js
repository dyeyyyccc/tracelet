// Runs before first paint (CSP blocks inline scripts, so it is a file):
// apply the saved theme so a dark-mode user never sees a light flash.
try {
  const t = localStorage.getItem('tracelet-theme');
  if (t === 'light' || t === 'dark') document.documentElement.dataset.theme = t;
} catch {}
