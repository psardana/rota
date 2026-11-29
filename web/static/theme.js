// Applied before the page paints, so the theme never flashes.
(function () {
  var asked = new URLSearchParams(location.search).get('theme');
  if (asked === 'light' || asked === 'system' || asked === 'dark') localStorage.setItem('rota-theme', asked);
  var pref = localStorage.getItem('rota-theme') || 'light';
  var dark = pref === 'dark' || (pref === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  document.documentElement.dataset.pref = pref;
})();
