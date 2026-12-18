// Oat owns the drawer. Keep its accessibility state in sync and support Escape.
(function () {
  'use strict';
  var layout = document.querySelector('[data-sidebar-layout]');
  if (!layout) { return; }
  var toggle = layout.querySelector('[data-sidebar-toggle]');
  var sidebar = layout.querySelector('[data-sidebar]');
  var mobile = window.matchMedia('(max-width: 768px)');
  function sync() {
    var open = layout.hasAttribute('data-sidebar-open');
    toggle.setAttribute('aria-expanded', String(open));
    toggle.setAttribute('aria-label', open ? "Close menu" : "Open menu");
    sidebar.inert = mobile.matches && !open;
  }
  document.addEventListener('click', sync);
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && layout.hasAttribute('data-sidebar-open')) {
      layout.removeAttribute('data-sidebar-open');
      sync();
      toggle.focus();
    }
  });
  mobile.addEventListener('change', function () {
    layout.removeAttribute('data-sidebar-open');
    sync();
  });
  sidebar.querySelectorAll('nav a').forEach(function (a) {
    var section = a.getAttribute('href');
    var path = location.pathname;
    var current = section === '/admin/'
      ? path === '/admin/' || path === '/admin' || /^\/admin\/(articles|posts)(\/|$)/.test(path)
      : path === section || path.indexOf(section + '/') === 0;
    if (current) { a.setAttribute('aria-current', 'page'); }
  });
  sync();
})();