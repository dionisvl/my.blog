// Visual editor for the body of a legacy article. Jodit keeps arbitrary markup (classes, styles, tables, divs):
// every stored legacy body comes back with the same DOM. Without the bundle the plain HTML text box stays.
(function () {
  'use strict';
  var area = document.getElementById('p-content');
  if (!area || !window.Jodit) { return; }

  var editor = window.Jodit.make(area, {
    theme: 'dark',
    height: 640,
    minHeight: 320,
    language: 'en',
    // Plain text area for the HTML view: the default loads Ace from a CDN, which the CSP forbids.
    sourceEditor: 'area',
    beautifyHTML: false,
    askBeforePasteHTML: false,
    askBeforePasteFromWord: false,
    showCharsCounter: false,
    showWordsCounter: false,
    showXPathInStatusbar: false,
    // Keep the stored markup as it is: no tag replacement, no added or removed elements.
    cleanHTML: {
      replaceOldTags: false,
      fillEmptyParagraph: false,
      removeEmptyElements: false,
      denyTags: false,
      allowTags: false,
    },
    disablePlugins: ['speech-recognize', 'ai-assistant', 'powered-by-jodit', 'about', 'file', 'video', 'media', 'print', 'preview', 'spellcheck'],
    buttons: [
      'bold', 'italic', 'underline', 'strikethrough', '|',
      'paragraph', 'ul', 'ol', 'brush', '|',
      'link', 'image', 'table', 'hr', '|',
      'left', 'center', 'right', '|',
      'undo', 'redo', '|',
      'source', 'fullsize',
    ],
  });

  // Write the current markup back before the form is sent, also when the HTML view is open.
  area.form.addEventListener('submit', function () { editor.synchronizeValues(); });
})();
