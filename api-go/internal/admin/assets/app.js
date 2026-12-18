// Admin lists: DataTables 2 with local jQuery.
//  - #articles: the article list. Search, filters, sort, page size and page live in the URL and sessionStorage,
//    so returning to the list restores the same view.
//  - table[data-datatable]: ordinary lists. Columns marked data-orderable="false" in their header are not sortable.
//    DataTables saves search, page size and page per path (its default storage key contains location.pathname).
(function () {
  'use strict';
  var $ = window.jQuery;
  if (!$ || !$.fn.dataTable) {
    return;
  }

  // English labels shared by every list.
  var EN_LANG = {
    search: "Search:",
    lengthMenu: "Show _MENU_ entries",
    info: "Showing _START_ to _END_ of _TOTAL_ entries",
    infoEmpty: "No entries",
    infoFiltered: "(filtered from _MAX_ entries)",
    zeroRecords: "No matching entries",
    paginate: { first: "First", previous: "Previous", next: "Next", last: "Last" }
  };

  function initArticles(table) {
    var KEY = 'admin-articles-state-v2';
    var LENGTHS = [10, 25, 50, 100];
    var LOCALES = Array.from(document.querySelectorAll('#loc option')).map(function (o) { return o.value; });
    var STATUSES = ['all', 'published', 'draft', 'missing'];
    var COLUMNS = Array.from(table.querySelectorAll('thead th')).map(function (_th, i) { return String(i); });

    var params = new URLSearchParams(location.search);
    if (!params.toString()) {
      try {
        params = new URLSearchParams(sessionStorage.getItem(KEY) || '');
      } catch (e) {
        params = new URLSearchParams('');
      }
    }
    function pick(name, allowed, fallback) {
      var v = params.get(name);
      return allowed.indexOf(v) >= 0 ? v : fallback;
    }

    var len = Number(pick('len', LENGTHS.map(String), '25'));
    var col = pick('col', COLUMNS, '5');
    var dir = pick('dir', ['asc', 'desc'], 'desc');
    var page = Math.max(1, parseInt(params.get('page'), 10) || 1);

    var $q = $('#q');
    var $loc = $('#loc');
    var $st = $('#st');
    var $field = $('#sort-field');
    var $dir = $('#sort-dir');
    $q.val(params.get('q') || '');
    $loc.val(pick('loc', LOCALES, 'all'));
    $st.val(pick('st', STATUSES, 'all'));
    $field.val(col);
    $dir.val(dir);

    var dt = null;

    // Locale and status filters read translation entries and the legacy state. A legacy post
    // without a classified locale matches only the all-language filter, through data-legacy.
    $.fn.dataTable.ext.search.push(function (settings, _data, index) {
      if (!dt || settings.nTable !== table) {
        return true;
      }
      var row = dt.row(index).node();
      var locale = $loc.val();
      var status = $st.val();
      var matches = function (state) {
        return status === 'all' || state === status;
      };
      function stateFor(code) {
        var entry = Array.from(row.querySelectorAll('[data-locale]')).find(function (e) { return e.dataset.locale === code; });
        return entry ? entry.dataset.state : (row.dataset.translatable === 'true' ? 'missing' : 'none');
      }
      if (locale === 'all') {
        return status === 'all' || matches(row.dataset.legacy) || LOCALES.some(function (code) { return code !== 'all' && matches(stateFor(code)); });
      }
      var state = stateFor(locale);
      return state !== 'none' && matches(state);
    });

    function save() {
      var order = dt.order()[0] || [5, 'desc'];
      var out = new URLSearchParams();
      if ($q.val()) { out.set('q', $q.val()); }
      if ($loc.val() !== 'all') { out.set('loc', $loc.val()); }
      if ($st.val() !== 'all') { out.set('st', $st.val()); }
      out.set('len', String(dt.page.len()));
      out.set('col', String(order[0]));
      out.set('dir', String(order[1]));
      out.set('page', String(dt.page() + 1));
      var qs = out.toString();
      history.replaceState(null, '', location.pathname + '?' + qs);
      try {
        sessionStorage.setItem(KEY, qs);
      } catch (e) {
        // Storage may be disabled; the URL still carries the state.
      }
    }

    // The header may be hidden on small screens, so the sort controls mirror the DataTables order.
    function syncSortControls() {
      var order = dt.order()[0];
      if (order) {
        $field.val(String(order[0]));
        $dir.val(order[1]);
      }
    }
    function applySort() {
      dt.order([[Number($field.val()), $dir.val()]]).draw();
    }

    dt = $(table).DataTable({
      pageLength: len,
      lengthMenu: LENGTHS,
      order: [[Number(col), dir]],
      search: { search: params.get('q') || '' },
      layout: { topStart: 'pageLength', topEnd: null, bottomStart: 'info', bottomEnd: 'paging' },
      language: EN_LANG
    });

    // Apply the locale and status filters first, then clamp the saved page to the filtered result.
    dt.draw();
    var pages = Math.max(dt.page.info().pages, 1);
    dt.page(Math.min(page - 1, pages - 1)).draw('page');

    // Listeners and storage come last, so restoration never writes a partial state.
    $q.on('input', function () { dt.search(this.value).draw(); });
    $loc.on('change', function () { dt.draw(); });
    $st.on('change', function () { dt.draw(); });
    $field.on('change', applySort);
    $dir.on('change', applySort);
    dt.on('order.dt', syncSortControls);
    dt.on('draw', save);
    save();
  }

  function initList(table) {
    // Read the header labels before DataTables touches the table. Unsortable columns get no option.
    var options = [];
    var unsortable = [];
    Array.prototype.forEach.call(table.querySelectorAll('thead th'), function (th, i) {
      if (th.getAttribute('data-orderable') === 'false') {
        unsortable.push(i);
      } else {
        options.push({ index: i, label: th.textContent.trim() });
      }
    });
    var dt = $(table).DataTable({
      pageLength: 25,
      lengthMenu: [10, 25, 50, 100],
      order: [[0, 'asc']],
      stateSave: true,
      stateDuration: -1, // sessionStorage: the saved view lasts for this browser session only
      columnDefs: [{ targets: unsortable, orderable: false }],
      language: EN_LANG
    });
    addSortControls(dt, options);
  }

  // Native selects that mirror the header sort. They stay visible on every width, so a table whose headers are
  // hidden on small screens (see the 600px rules in app.css) can still be sorted.
  function addSortControls(dt, options) {
    var wrap = document.createElement('div');
    wrap.className = 'filters';

    var colLabel = document.createElement('label');
    colLabel.textContent = "Sort by";
    var col = document.createElement('select');
    options.forEach(function (o) {
      var opt = document.createElement('option');
      opt.value = String(o.index);
      opt.textContent = o.label;
      col.appendChild(opt);
    });
    colLabel.appendChild(col);

    var dirLabel = document.createElement('label');
    dirLabel.textContent = "Order";
    var dir = document.createElement('select');
    [['asc', "Ascending"], ['desc', "Descending"]].forEach(function (pair) {
      var opt = document.createElement('option');
      opt.value = pair[0];
      opt.textContent = pair[1];
      dir.appendChild(opt);
    });
    dirLabel.appendChild(dir);

    wrap.appendChild(colLabel);
    wrap.appendChild(dirLabel);
    var container = dt.table().container();
    container.parentNode.insertBefore(wrap, container);

    // Mirror the current DataTables order: the restored state at start, and header clicks afterwards.
    function sync() {
      var order = dt.order()[0];
      if (!order) {
        return;
      }
      if (col.querySelector('option[value="' + order[0] + '"]')) {
        col.value = String(order[0]);
      }
      dir.value = order[1];
    }
    function apply() {
      if (!col.value) {
        return;
      }
      dt.order([[Number(col.value), dir.value]]).draw();
    }
    col.addEventListener('change', apply);
    dir.addEventListener('change', apply);
    dt.on('order.dt', sync);
    sync();
  }

  var articles = document.getElementById('articles');
  if (articles) {
    initArticles(articles);
  }
  document.querySelectorAll('table[data-datatable]').forEach(initList);
})();