// dom-stub.mjs — the smallest DOM stand-in that app-lib.js needs.
//
// app-lib.js is deliberately DOM-light: only populateSelect touches the DOM,
// and only document.createElement('option') plus element.value/textContent/
// appendChild. No jsdom, no browser: this file covers exactly that surface.

export function installDomStub() {
  const created = [];

  function createElement(tag) {
    const el = {
      tagName: String(tag).toUpperCase(),
      children: [],
      _value: '',
      textContent: '',
      get value() {
        // A <select> reports the selected option's value.
        if (this.tagName === 'SELECT') {
          const picked = this.children.find(c => c.selected);
          return picked ? picked.value : '';
        }
        return this._value;
      },
      set value(v) {
        if (this.tagName === 'SELECT') {
          // Selecting a value marks the matching option, like a real select.
          const str = String(v);
          let matched = false;
          for (const c of this.children) {
            c.selected = c.value === str;
            if (c.selected) matched = true;
          }
          if (!matched) this._value = str;
          return;
        }
        this._value = String(v);
      },
      appendChild(child) {
        this.children.push(child);
        return child;
      },
      set innerHTML(v) {
        if (v === '') this.children = [];
        this._html = v;
      },
      get innerHTML() {
        return this._html || '';
      }
    };
    Object.defineProperty(el, 'options', {
      get() { return el.children; }
    });
    created.push(el);
    return el;
  }

  const previous = globalThis.document;
  globalThis.document = { createElement };
  return {
    createElement,
    created,
    uninstall() {
      if (previous === undefined) delete globalThis.document;
      else globalThis.document = previous;
    }
  };
}
