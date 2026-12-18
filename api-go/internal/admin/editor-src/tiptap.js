// Source of the editor bundle (assets/vendor/tiptap.js). Built with esbuild, not embedded as source.
// window.adminTiptap.mount(node, html, onChange) returns { supported, has, run, destroy }:
//  - supported is false when the StarterKit cannot return the stored HTML unchanged; the caller then keeps the HTML
//    in a plain text box and does not offer the visual editor for it;
//  - has(cmd) tells whether a toolbar command exists in this editor (bold, italic, h2, h3, bullet, ordered, link);
//  - run(cmd, href) runs a command; for link, an empty href removes the link.
import { Editor } from '@tiptap/core';
import StarterKit from '@tiptap/starter-kit';

// Only the surrounding whitespace is ignored. Spacing inside the markup is compared exactly, so a space between
// two inline elements is never lost. An empty document is compared as Tiptap writes it, "<p></p>".
function same(stored, produced) {
  const a = stored.trim();
  return (a === '' ? '<p></p>' : a) === produced.trim();
}

window.adminTiptap = {
  mount(node, html, onChange) {
    const editor = new Editor({
      element: node,
      extensions: [StarterKit],
      content: html,
      // The admin page loads no Tiptap stylesheet: its styles come from app.css under the CSP.
      injectCSS: false,
      editorProps: {
        attributes: { class: 'ed-tiptap', role: 'textbox', 'aria-multiline': 'true' },
      },
      // Content set on creation does not emit updates, so onChange only sees the user's edits.
      onUpdate: ({ editor: current }) => onChange(current.getHTML()),
    });

    const commands = {
      bold: () => editor.chain().focus().toggleBold().run(),
      italic: () => editor.chain().focus().toggleItalic().run(),
      h2: () => editor.chain().focus().toggleHeading({ level: 2 }).run(),
      h3: () => editor.chain().focus().toggleHeading({ level: 3 }).run(),
      bullet: () => editor.chain().focus().toggleBulletList().run(),
      ordered: () => editor.chain().focus().toggleOrderedList().run(),
      link: (href) => {
        const chain = editor.chain().focus().extendMarkRange('link');
        return href ? chain.setLink({ href }).run() : chain.unsetLink().run();
      },
    };
    const has = (cmd) =>
      Object.prototype.hasOwnProperty.call(commands, cmd) && (cmd !== 'link' || Boolean(editor.schema.marks.link));

    return {
      supported: same(html, editor.getHTML()),
      has,
      run(cmd, href) {
        if (has(cmd)) {
          commands[cmd](href);
        }
      },
      destroy() {
        editor.destroy();
      },
    };
  },
};
