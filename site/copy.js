// Copy buttons on the install commands. They stay hidden without a
// clipboard (or without JS), and the command can still be selected.
for (const btn of document.querySelectorAll('.cmd .cp')) {
  if (!navigator.clipboard) continue;
  btn.hidden = false;
  btn.setAttribute('aria-label', 'Copy command');
  btn.addEventListener('click', async () => {
    const text = btn.parentElement.querySelector('code').textContent;
    try {
      await navigator.clipboard.writeText(text);
      btn.textContent = 'copied';
      btn.dataset.done = '';
    } catch {
      btn.textContent = 'failed';
    }
    setTimeout(() => {
      btn.textContent = 'copy';
      delete btn.dataset.done;
    }, 1600);
  });
}
