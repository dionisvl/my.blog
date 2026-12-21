// Article editor (admin). Plain browser script. Every dynamic string comes from the page config and is set with
// textContent or value; nothing is parsed as HTML. Values the form does not show are kept as they are.
(function () {
  'use strict';

  var form = document.getElementById('article-form');
  var configNode = document.getElementById('article-config');
  var host = document.getElementById('ed-body');
  var docField = document.getElementById('doc-field');
  var status = document.getElementById('ed-status');
  if (!form || !configNode || !host || !docField) { return; }

  var cfg = JSON.parse(configNode.textContent);
  var L = cfg.labels;
  var F = L.fields;
  var storedText = docField.value; // the document as stored; a save that changes no block sends it unchanged
  var doc = cfg.doc;               // null when the stored text is not JSON
  var dirty = cfg.dirty === true;  // unsaved text in the form, including a refused save that was reloaded
  var blocksDirty = false;         // the document changed, so it is serialized again
  var leaving = false;             // a confirmed navigation must not ask a second time
  var blockMode = false;           // the user works with the block list
  var openBlock = null;
  var insertAt = -1;
  var invalid = {};                // field token -> true while its JSON text does not parse
  var pendingText = new WeakMap(); // object -> { key: text } of JSON fields the user is still typing
  var mounts = [];                 // functions that destroy rich text editors, run before every render
  var afterRender = [];            // functions that mount rich text editors once their nodes are in the page
  var counter = 0;

  var VARIANTS = [['primary', F.variantPrimary], ['ghost', F.variantGhost]];
  var RATINGS = [['', F.ratingNone], ['good', F.ratingGood], ['mixed', F.ratingMixed], ['bad', F.ratingBad],
    ['neutral', F.ratingNeutral]];

  function isObject(v) { return v !== null && typeof v === 'object' && !Array.isArray(v); }
  function el(tag, attrs, kids) {
    var node = document.createElement(tag);
    Object.keys(attrs || {}).forEach(function (k) {
      if (k === 'text') { node.textContent = attrs[k]; } else { node.setAttribute(k, attrs[k]); }
    });
    (kids || []).forEach(function (c) { if (c) { node.appendChild(c); } });
    return node;
  }
  function newId(prefix) {
    counter += 1;
    return prefix + Math.random().toString(36).slice(2, 8) + counter;
  }
  function setStatus(text) { if (status) { status.textContent = text; } }
  function refreshTransitions() {
    Array.prototype.forEach.call(document.querySelectorAll('form[data-transition] button'), function (b) {
      b.disabled = dirty;
    });
  }
  // changed marks the form dirty. blocks is true when the document itself changed.
  function changed(blocks) {
    dirty = true;
    if (blocks) { blocksDirty = true; }
    setStatus(L.unsaved);
    refreshTransitions();
  }
  function field(label, control) {
    if (!control.id) { control.id = newId('ed'); }
    return el('div', { class: 'form-group' }, [el('label', { for: control.id, text: label }), control]);
  }
  function idLine(item) {
    return el('p', { class: 'ed-id', text: F.id + ': ' + String(item.id) });
  }

  // Text bound to obj[key]. An optional field is removed from the object while it is empty.
  function textField(obj, key, label, optional, multiline) {
    var control = multiline
      ? el('textarea', { class: 'form-control', rows: '3' })
      : el('input', { type: 'text', class: 'form-control' });
    control.value = obj[key] == null ? '' : String(obj[key]);
    control.addEventListener('input', function () {
      if (optional && control.value === '') { delete obj[key]; } else { obj[key] = control.value; }
      changed(true);
    });
    return field(label, control);
  }
  function selectField(obj, key, label, options, optional) {
    var select = el('select', { class: 'form-control' });
    var current = obj[key] == null ? '' : String(obj[key]);
    var known = options.some(function (o) { return o[0] === current; });
    if (!known && current !== '') { options = options.concat([[current, current]]); }
    options.forEach(function (o) { select.appendChild(el('option', { value: o[0], text: o[1] })); });
    select.value = current;
    select.addEventListener('change', function () {
      if (optional && select.value === '') { delete obj[key]; } else { obj[key] = select.value; }
      changed(true);
    });
    return field(label, select);
  }
  // A checkbox. When keepFalse is false, an unchecked box removes the key.
  function checkField(obj, key, label, keepFalse) {
    var box = el('input', { type: 'checkbox' });
    box.checked = obj[key] === true;
    box.addEventListener('change', function () {
      if (box.checked || keepFalse) { obj[key] = box.checked; } else { delete obj[key]; }
      changed(true);
    });
    return el('div', { class: 'checkbox' }, [el('label', {}, [box, document.createTextNode(' ' + label)])]);
  }
  // A JSON text field for a value without a visual form. Text that does not parse is kept per object, shown again
  // after every render, and blocks saving until it is fixed.
  function jsonField(obj, key, label) {
    var area = el('textarea', { class: 'form-control mono', rows: '10' });
    var store = pendingText.get(obj) || {};
    pendingText.set(obj, store);
    var token = newId('j');
    var pending = Object.prototype.hasOwnProperty.call(store, key);
    if (pending) { area.value = store[key]; } else if (obj[key] !== undefined) { area.value = JSON.stringify(obj[key], null, 2); }
    if (pending) { invalid[token] = true; area.setAttribute('aria-invalid', 'true'); }
    area.addEventListener('input', function () {
      try {
        obj[key] = JSON.parse(area.value);
        delete store[key];
        delete invalid[token];
        area.removeAttribute('aria-invalid');
      } catch (e) {
        store[key] = area.value;
        invalid[token] = true;
        area.setAttribute('aria-invalid', 'true');
      }
      changed(true);
    });
    return field(label, area);
  }

  // Rich text. Tiptap edits the markup only when it can return it unchanged; otherwise, and when the bundle is
  // missing, the HTML is shown in a plain text box and the visual editor is not offered for it.
  function richField(obj, key, label) {
    var surface = el('div', { class: 'ed-surface' });
    var source = el('textarea', { class: 'form-control mono', rows: '8' });
    var note = el('p', { class: 'warn', role: 'status' });
    var toggle = el('button', { type: 'button', class: 'outline' });
    var toolbar = el('div', { class: 'ed-toolbar', role: 'toolbar', 'aria-label': F.toolbar });
    var handle = null;
    var visualOK = Boolean(window.adminTiptap);
    var buttons = [];

    function text() { return obj[key] == null ? '' : String(obj[key]); }
    function destroyHandle() {
      if (handle) { handle.destroy(); handle = null; }
      buttons.forEach(function (b) { b.disabled = true; });
    }
    function showSource(message) {
      destroyHandle();
      surface.hidden = true;
      source.value = text();
      source.hidden = false;
      note.textContent = message || '';
      toggle.textContent = L.visual;
      toggle.disabled = !visualOK;
    }
    function showVisual() {
      source.hidden = true;
      surface.hidden = false;
      note.textContent = '';
      toggle.textContent = L.htmlSource;
      toggle.disabled = false;
      if (!window.adminTiptap) { showSource(L.noEditor); return; }
      try {
        handle = window.adminTiptap.mount(surface, text(), function (html) { obj[key] = html; changed(true); });
      } catch (e) {
        visualOK = false;
        showSource(L.noEditor);
        return;
      }
      if (!handle.supported) {
        visualOK = false;
        showSource(L.unsupportedMarkup);
        return;
      }
      visualOK = true;
      buttons.forEach(function (b) { b.disabled = !handle.has(b.getAttribute('data-cmd')); });
    }
    function run(cmd) {
      if (!handle) { return; }
      var href = null;
      if (cmd === 'link') {
        href = window.prompt(F.linkPrompt, '');
        if (href === null) { return; }
        href = href.trim();
        if (href !== '' && !/^(https?:\/\/|\/(?!\/))/.test(href)) { note.textContent = F.linkInvalid; return; }
      }
      handle.run(cmd, href);
    }

    [['bold', F.fmtBold], ['italic', F.fmtItalic], ['h2', F.fmtH2], ['h3', F.fmtH3],
      ['bullet', F.fmtBullet], ['ordered', F.fmtOrdered], ['link', F.fmtLink]].forEach(function (c) {
      var b = el('button', { type: 'button', class: 'outline', 'data-cmd': c[0], text: c[1] });
      b.disabled = true;
      b.addEventListener('click', function () { run(c[0]); });
      buttons.push(b);
      toolbar.appendChild(b);
    });
    source.addEventListener('input', function () { obj[key] = source.value; changed(true); });
    toggle.addEventListener('click', function () {
      if (source.hidden) { showSource(''); } else { showVisual(); }
    });
    mounts.push(destroyHandle);

    afterRender.push(showVisual);
    return el('div', { class: 'ed-rich', role: 'group', 'aria-label': label }, [
      el('div', { class: 'ed-label', text: label }), toolbar, surface, source, note, toggle
    ]);
  }

  // A list of items. Each item has its own fields and a remove button. hooks.added and hooks.removed let a parent
  // keep related lists in step, such as table cells that follow the columns.
  function listField(obj, key, label, make, fieldsOf, addLabel, hooks) {
    if (!Array.isArray(obj[key])) { return jsonField(obj, key, label); }
    var box = el('fieldset', { class: 'ed-list' }, [el('legend', { text: label })]);
    obj[key].forEach(function (item, i) {
      var remove = el('button', { type: 'button', class: 'outline', 'data-variant': 'danger', text: L.remove });
      remove.addEventListener('click', function () {
        if (!window.confirm(L.confirmRemove)) { return; }
        obj[key].splice(i, 1);
        if (hooks && hooks.removed) { hooks.removed(i); }
        changed(true);
        render();
      });
      var fields = isObject(item) ? fieldsOf(item) : [jsonField(obj[key], i, label)];
      box.appendChild(el('div', { class: 'ed-item' }, fields.concat([remove])));
    });
    var add = el('button', { type: 'button', class: 'outline', text: addLabel || L.add });
    add.addEventListener('click', function () {
      obj[key].push(make());
      if (hooks && hooks.added) { hooks.added(); }
      changed(true);
      render();
    });
    box.appendChild(add);
    return box;
  }

  // Optional object: shown when present, added and removed by buttons, never created silently.
  function objectField(obj, key, label, fieldsOf, make) {
    if (obj[key] !== undefined && !isObject(obj[key])) { return jsonField(obj, key, label); }
    var box = el('fieldset', { class: 'ed-list' }, [el('legend', { text: label })]);
    if (!isObject(obj[key])) {
      var add = el('button', { type: 'button', class: 'outline', text: L.add });
      add.addEventListener('click', function () { obj[key] = make(); changed(true); render(); });
      box.appendChild(add);
      return box;
    }
    var remove = el('button', { type: 'button', class: 'outline', 'data-variant': 'danger', text: L.remove });
    remove.addEventListener('click', function () {
      if (!window.confirm(L.confirmRemove)) { return; }
      delete obj[key];
      changed(true);
      render();
    });
    box.appendChild(el('div', { class: 'ed-item' }, fieldsOf(obj[key]).concat([remove])));
    return box;
  }

  // Lines of text bound to an array of strings. An empty text removes the key.
  function bulletsField(p) {
    if (p.bullets !== undefined && !Array.isArray(p.bullets)) { return jsonField(p, 'bullets', F.bullets); }
    var area = el('textarea', { class: 'form-control', rows: '4' });
    area.value = (p.bullets || []).join('\n');
    area.addEventListener('input', function () {
      var lines = area.value.split('\n').map(function (s) { return s.trim(); }).filter(function (s) { return s !== ''; });
      if (lines.length === 0) { delete p.bullets; } else { p.bullets = lines; }
      changed(true);
    });
    return field(F.bullets, area);
  }

  function cellsField(row, columns) {
    if (!Array.isArray(row.cells)) { return jsonField(row, 'cells', F.cells); }
    var nodes = [];
    var cols = Array.isArray(columns) ? columns : [];
    var n = Math.max(cols.length, row.cells.length);
    for (var ci = 0; ci < n; ci += 1) {
      var name = isObject(cols[ci]) && cols[ci].name ? String(cols[ci].name) : String(ci + 1);
      var cell = row.cells[ci];
      if (cell === undefined) {
        nodes.push(el('p', { class: 'warn', text: name + ': ' + F.missingCell }));
      } else if (!isObject(cell)) {
        nodes.push(jsonField(row.cells, ci, name));
      } else {
        nodes.push(el('div', { class: 'ed-cell' }, [
          el('p', { class: 'ed-label', text: name }),
          textField(cell, 'value', F.cellValue, false, false),
          selectField(cell, 'rating', F.cellRating, RATINGS, true),
          textField(cell, 'note', F.note, true, true)
        ]));
      }
    }
    return el('div', { class: 'ed-cells' }, nodes);
  }

  function labelsField(p) {
    if (!isObject(p.labels)) { return jsonField(p, 'labels', F.labels); }
    return el('fieldset', { class: 'ed-list' }, [el('legend', { text: F.labels }),
      textField(p.labels, 'selectedTable', F.selectedTable, false, false),
      textField(p.labels, 'stickyCaption', F.stickyCaption, false, false),
      textField(p.labels, 'ctaAria', F.ctaAria, false, false),
      textField(p.labels, 'mobileHint', F.mobileHint, false, false)]);
  }

  function ctaFields(c) {
    return [textField(c, 'label', F.label, false, false), textField(c, 'url', F.url, false, false),
      selectField(c, 'variant', F.variant, VARIANTS, false), checkField(c, 'sponsored', F.sponsored, true)];
  }
  function newCTA() { return { label: '', url: '', variant: 'primary', sponsored: false }; }

  // The block forms. Each returns the fields of one block type; unknown keys of a block are not touched.
  var FIELDS = {
    richText: function (p) { return [richField(p, 'html', L.text)]; },
    faq: function (p) {
      return [textField(p, 'heading', F.heading, false, false),
        listField(p, 'items', L.items, function () { return { id: newId('q'), question: '', answerHtml: '' }; },
          function (item) {
            return [idLine(item), textField(item, 'question', F.question, false, false),
              richField(item, 'answerHtml', F.answer)];
          }, L.addQuestion)];
    },
    sources: function (p) {
      return [textField(p, 'heading', F.heading, false, false),
        listField(p, 'items', L.items, function () { return { id: newId('s'), label: '', url: '' }; },
          function (item) {
            return [idLine(item), textField(item, 'label', F.itemName, false, false),
              textField(item, 'url', F.itemURL, false, false), textField(item, 'publisher', F.publisher, true, false),
              textField(item, 'accessed_at', F.accessed, true, false), checkField(item, 'sponsored', F.sponsored, false)];
          }, L.addSource)];
    },
    cta: function (p) {
      return ctaFields(p).concat([textField(p, 'title', F.ctaTitle, true, false),
        textField(p, 'text', F.ctaText, true, true), checkField(p, 'sticky', F.sticky, false)]);
    },
    sponsoredDisclosure: function (p) {
      return [textField(p, 'text', F.disclosure, false, true),
        textField(p, 'learnMoreLabel', F.learnLabel, true, false), textField(p, 'learnMoreUrl', F.learnURL, true, false)];
    },
    productCard: function (p) {
      var out = [textField(p, 'title', F.title, false, false), textField(p, 'badge', F.badge, true, false),
        textField(p, 'tag', F.tag, true, false), textField(p, 'summary', F.summary, true, true), bulletsField(p),
        selectField(p, 'rating', F.rating, RATINGS, true), textField(p, 'note', F.note, true, true),
        objectField(p, 'cta', F.mainCTA, ctaFields, newCTA)];
      if (p.secondaryCta !== undefined) { out.push(el('p', { class: 'warn', text: F.unknownNote })); }
      return out;
    },
    comparisonTable: function (p) {
      var rowCells = function () {
        return (Array.isArray(p.columns) ? p.columns : []).map(function () { return { value: '' }; });
      };
      return [textField(p, 'caption', F.caption, false, false), textField(p, 'criteriaLabel', F.criteria, false, false),
        listField(p, 'columns', F.columns, function () { return { id: newId('c'), name: '' }; },
          function (col) {
            return [idLine(col), textField(col, 'id', F.colID, false, false), textField(col, 'name', F.colName, false, false),
              textField(col, 'subtitle', F.colSubtitle, true, false)];
          }, F.addColumn, {
            added: function () {
              if (!Array.isArray(p.rows)) { return; }
              p.rows.forEach(function (r) { if (isObject(r) && Array.isArray(r.cells)) { r.cells.push({ value: '' }); } });
            },
            removed: function (i) {
              if (!Array.isArray(p.rows)) { return; }
              p.rows.forEach(function (r) { if (isObject(r) && Array.isArray(r.cells)) { r.cells.splice(i, 1); } });
            }
          }),
        listField(p, 'rows', F.rows, function () { return { id: newId('r'), label: '', cells: rowCells() }; },
          function (row) {
            return [idLine(row), textField(row, 'id', F.rowID, false, false), textField(row, 'label', F.rowLabel, false, false),
              cellsField(row, p.columns)];
          }, F.addRow)];
    },
    cardSelector: function (p) {
      return [textField(p, 'heading', F.heading, false, false), textField(p, 'groupLabel', F.groupLabel, false, false),
        textField(p, 'targetBlockId', F.targetBlock, false, false),
        textField(p, 'defaultOptionId', F.defaultOption, false, false),
        listField(p, 'options', F.options, function () { return { id: newId('o'), label: '', columnId: '' }; },
          function (o) {
            return [textField(o, 'id', F.optionID, false, false), textField(o, 'label', F.optionLabel, false, false),
              textField(o, 'columnId', F.optionColumn, false, false)];
          }, F.addOption),
        labelsField(p)];
    },
    customCode: function (p) {
      return [el('p', { class: 'warn', text: F.codeNote }), textField(p, 'html', F.html, true, true),
        textField(p, 'css', F.css, true, true), textField(p, 'js', F.js, true, true)];
    }
  };

  // Empty values for a new block. Optional keys are left out until they are filled in.
  var MAKE = {
    richText: function () { return { html: '' }; },
    faq: function () { return { heading: '', items: [{ id: newId('q'), question: '', answerHtml: '' }] }; },
    sources: function () { return { heading: '', items: [{ id: newId('s'), label: '', url: '' }] }; },
    cta: newCTA,
    sponsoredDisclosure: function () { return { text: '' }; },
    comparisonTable: function () {
      return {
        caption: '', criteriaLabel: '',
        columns: [{ id: newId('c'), name: '' }, { id: newId('c'), name: '' }],
        rows: [{ id: newId('r'), label: '', cells: [{ value: '' }, { value: '' }] }]
      };
    },
    productCard: function () { return { title: '' }; },
    cardSelector: function () {
      return {
        heading: '', groupLabel: '', targetBlockId: '', defaultOptionId: '',
        options: [{ id: newId('o'), label: '', columnId: '' }, { id: newId('o'), label: '', columnId: '' }],
        labels: { selectedTable: '', stickyCaption: '', ctaAria: '', mobileHint: '' }
      };
    },
    customCode: function () { return {}; }
  };

  // typeName returns the Russian name of a block type. Only the known keys are looked up, never prototype members.
  function typeName(t) {
    return L.types && Object.prototype.hasOwnProperty.call(L.types, t) ? L.types[t] : String(t);
  }

  function blockFields(block) {
    var known = Object.prototype.hasOwnProperty.call(FIELDS, block.type);
    if (!isObject(block.props) || !known) { return [jsonField(block, 'props', L.json)]; }
    return FIELDS[block.type](block.props);
  }

  function blockPreview(block) {
    var p = block.props;
    if (!isObject(p)) { return ''; }
    var text = [p.heading, p.caption, p.title, p.label, p.text, p.groupLabel]
      .find(function (value) { return typeof value === 'string' && value.trim(); });
    if (!text && block.type === 'richText' && typeof p.html === 'string') {
      text = p.html.replace(/<[^>]*>/g, ' ').replace(/&nbsp;/g, ' ').replace(/&amp;/g, '&');
    }
    if (!text && Array.isArray(p.items) && isObject(p.items[0])) { text = p.items[0].question || p.items[0].label; }
    return typeof text === 'string' ? text.replace(/\s+/g, ' ').trim().slice(0, 100) : '';
  }

  function focusBlock(i) {
    host.querySelectorAll('.ed-block-toggle')[i].focus({ preventScroll: true });
  }

  function mountPendingEditors() {
    var ready = afterRender;
    afterRender = [];
    ready.forEach(function (mount) { mount(); });
  }

  function switchBlock(block, i) {
    if (Object.keys(invalid).length) { setStatus(L.invalid); return; }
    var previous = host.querySelector('.ed-block-toggle[aria-expanded="true"]');
    var closing = openBlock === block;
    if (previous) {
      var old = document.getElementById(previous.getAttribute('aria-controls'));
      var cleanup = mounts;
      mounts = [];
      previous.setAttribute('aria-expanded', 'false');
      old.inert = true;
      old.classList.remove('is-open');
      old.finishClosing = function () {
        window.clearTimeout(timer);
        cleanup.forEach(function (destroy) { destroy(); });
        old.firstElementChild.textContent = '';
        old.finishClosing = null;
      };
      var timer = window.setTimeout(old.finishClosing, 200);
      if (window.matchMedia('(prefers-reduced-motion: reduce)').matches) { old.finishClosing(); }
      var preview = blockPreview(openBlock);
      var snippet = previous.querySelector('.ed-block-preview');
      snippet.textContent = preview;
      snippet.hidden = !preview;
    }
    openBlock = closing ? null : block;
    if (closing) { return; }
    var next = host.querySelectorAll('.ed-block-toggle')[i];
    var panel = document.getElementById(next.getAttribute('aria-controls'));
    if (panel.finishClosing) { panel.finishClosing(); }
    fillBlockPanel(panel, block, i);
    panel.inert = false;
    next.setAttribute('aria-expanded', 'true');
    mountPendingEditors();
    panel.getBoundingClientRect(); // Commit the collapsed height before starting the transition.
    panel.classList.add('is-open');
  }

  function moveBlock(i, d) {
    var j = i + d;
    if (j < 0 || j >= doc.blocks.length) { return; }
    var t = doc.blocks[i];
    doc.blocks[i] = doc.blocks[j];
    doc.blocks[j] = t;
    insertAt = -1;
    changed(true);
    render();
    focusBlock(j);
  }

  function blockPanel(block, i) {
    var expanded = openBlock === block;
    var panelID = 'ed-block-panel-' + i;
    var typeLabel = typeName(block.type);
    var preview = blockPreview(block);
    var toggle = el('button', { type: 'button', class: 'outline ed-block-toggle', 'aria-expanded': String(expanded),
      'aria-controls': panelID }, [el('strong', { text: (i + 1) + '. ' + typeLabel }),
      el('span', Object.assign({ class: 'ed-block-preview', text: preview }, preview ? {} : { hidden: '' }))]);
    toggle.addEventListener('click', function () { switchBlock(block, i); });
    var up = el('button', { type: 'button', class: 'outline ed-block-move', 'aria-label': L.up, title: L.up, text: '↑' });
    var down = el('button', { type: 'button', class: 'outline ed-block-move', 'aria-label': L.down, title: L.down, text: '↓' });
    up.disabled = i === 0;
    down.disabled = i === doc.blocks.length - 1;
    up.addEventListener('click', function () { moveBlock(i, -1); });
    down.addEventListener('click', function () { moveBlock(i, 1); });
    var panel = el('div', { id: panelID, class: 'ed-block-panel' + (expanded ? ' is-open' : '') }, [el('div', { class: 'ed-block-clip' })]);
    panel.inert = !expanded;
    if (expanded) { fillBlockPanel(panel, block, i); }
    return el('section', { class: 'ed-block', 'aria-label': typeLabel }, [
      el('header', { class: 'ed-block-row' }, [toggle, up, down]), panel
    ]);
  }

  function fillBlockPanel(panel, block, i) {
    var remove = el('button', { type: 'button', class: 'outline', 'data-variant': 'danger', text: L.remove });
    remove.addEventListener('click', function () {
      if (!window.confirm(L.confirmRemove)) { return; }
      doc.blocks.splice(i, 1);
      openBlock = null;
      insertAt = -1;
      changed(true);
      render();
      if (doc.blocks.length) { focusBlock(Math.min(i, doc.blocks.length - 1)); }
      else { host.querySelector('.ed-add select').focus(); }
    });
    panel.firstElementChild.appendChild(el('div', { class: 'ed-block-content' }, [
      el('small', { class: 'ed-id', text: '#' + String(block.id) }),
      el('div', { class: 'ed-body' }, blockFields(block)), remove
    ]));
  }

  function addBlockRow(i) {
    if (doc.blocks.length && insertAt !== i) {
      var label = L.add + ' · ' + (i + 1);
      var plus = el('button', { type: 'button', class: 'outline ed-insert', 'aria-label': label, title: label, text: '+' });
      plus.addEventListener('click', function () {
        insertAt = i;
        render();
        host.querySelector('.ed-add select').focus();
      });
      return plus;
    }
    var select = el('select', { class: 'form-control', 'aria-label': L.blockType });
    Object.keys(MAKE).forEach(function (t) { select.appendChild(el('option', { value: t, text: typeName(t) })); });
    var add = el('button', { type: 'button', class: 'outline', text: L.add });
    add.addEventListener('click', function () {
      if (Object.keys(invalid).length) { setStatus(L.invalid); return; }
      var type = select.value;
      blockMode = true;
      openBlock = { id: newId('b'), type: type, props: MAKE[type]() };
      doc.blocks.splice(i, 0, openBlock);
      insertAt = -1;
      changed(true);
      render();
      focusBlock(i);
    });
    return el('div', { class: 'ed-add' }, [select, add]);
  }

  // The simple workflow is a document with exactly one rich text block. Anything else opens the block list.
  function isSimple() {
    return !blockMode && doc.blocks.length === 1 && isObject(doc.blocks[0]) && doc.blocks[0].type === 'richText' &&
      isObject(doc.blocks[0].props);
  }

  function renderRaw(message) {
    host.appendChild(el('p', { class: 'error', role: 'alert', text: message }));
    var raw = el('textarea', { id: 'ed-raw', class: 'form-control mono', rows: '16' });
    raw.value = storedText;
    raw.addEventListener('input', function () { changed(true); });
    host.appendChild(raw);
  }

  function renderReadOnly() {
    host.appendChild(el('p', { class: 'warn', text: L.readOnly }));
    host.appendChild(el('pre', { class: 'mono ed-readonly', text: storedText }));
  }

  // build fills the host from the document. Rich text editors are queued and mounted after the nodes are in place.
  function build() {
    if (!cfg.editable) { renderReadOnly(); return; }
    if (!doc || !Array.isArray(doc.blocks)) { renderRaw(L.unreadable); return; }
    if (isSimple()) {
      host.appendChild(el('h2', { text: L.simpleBody }));
      host.appendChild(el('div', { class: 'ed-body' }, blockFields(doc.blocks[0])));
      var more = el('button', { type: 'button', class: 'outline', text: L.switchToBlocks });
      more.addEventListener('click', function () { blockMode = true; render(); });
      host.appendChild(more);
      return;
    }
    doc.blocks.forEach(function (block, i) {
      host.appendChild(addBlockRow(i));
      host.appendChild(blockPanel(block, i));
    });
    host.appendChild(addBlockRow(doc.blocks.length));
  }

  function render() {
    mounts.forEach(function (destroy) { destroy(); });
    mounts = [];
    host.textContent = '';
    invalid = {};
    afterRender = [];
    build();
    mountPendingEditors();
  }

  // The text sent with the form, or null when a JSON field is invalid. A save that changed no block sends the
  // stored text unchanged, so numbers and key order are kept.
  function serialize() {
    var raw = document.getElementById('ed-raw');
    if (raw) { return raw.value; }
    if (!blocksDirty) { return storedText; }
    if (Object.keys(invalid).length > 0) { return null; }
    return JSON.stringify(doc);
  }

  form.addEventListener('submit', function (event) {
    if (!cfg.editable) { event.preventDefault(); return; }
    var text = serialize();
    if (text === null) {
      event.preventDefault();
      setStatus(L.invalid);
      return;
    }
    docField.value = text;
    dirty = false;
    leaving = true;
  });

  Array.prototype.forEach.call(document.querySelectorAll('form[data-transition]'), function (f) {
    f.addEventListener('submit', function (event) {
      if (dirty) {
        event.preventDefault();
        window.alert(L.saveFirst);
      }
    });
  });
  // Destructive forms ask first; the question text comes from the page config.
  Array.prototype.forEach.call(document.querySelectorAll('form[data-confirm]'), function (f) {
    f.addEventListener('submit', function (event) {
      if (!window.confirm(L.confirmCover)) { event.preventDefault(); }
    });
  });
  // One question per departure: the in-page confirm here, and no second prompt from beforeunload.
  Array.prototype.forEach.call(document.querySelectorAll('a.ed-tab'), function (a) {
    a.addEventListener('click', function (event) {
      if (!dirty) { return; }
      if (window.confirm(L.leave)) { leaving = true; } else { event.preventDefault(); }
    });
  });
  window.addEventListener('beforeunload', function (event) {
    if (dirty && !leaving) {
      event.preventDefault();
      event.returnValue = '';
    }
  });

  // The search preview follows the public page: the SEO title or the article title, then the site name; the SEO
  // description, else the summary, else the site default. Only textContent is set, from the form's current values.
  var P = cfg.preview || {};
  function val(id) {
    var node = document.getElementById(id);
    return node ? node.value : '';
  }
  function updatePreview() {
    var base = val('ed-meta-title') || val('ed-title');
    var title = base ? base + ' - ' + P.suffix : P.noTitle;
    var desc = (val('ed-meta-desc') || val('ed-summary')).trim() || P.description;
    var titleNode = document.getElementById('snip-title');
    var descNode = document.getElementById('snip-desc');
    if (titleNode) { titleNode.textContent = title; }
    if (descNode) { descNode.textContent = desc; }
  }

  // The title, summary and SEO fields are part of the save as well, so editing them makes the form dirty.
  ['ed-title', 'ed-summary', 'ed-meta-title', 'ed-meta-desc'].forEach(function (id) {
    var node = document.getElementById(id);
    if (node) {
      node.addEventListener('input', function () {
        changed(false);
        updatePreview();
      });
    }
  });

  if (dirty) { setStatus(L.unsaved); }
  refreshTransitions();
  updatePreview();
  render();
})();
