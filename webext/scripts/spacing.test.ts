import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { formatSource } from './spacing';

describe('webext semantic spacing', () => {
  it('inserts a blank line after multi-line control blocks and preserves single-line groups', () => {
    const input = [
      'export function example(flag: boolean, a: string, b: string) {',
      '  const params = new URLSearchParams();',
      '  if (a) params.set("a", a);',
      '  if (b) params.set("b", b);',
      '  if (!flag) {',
      '    return "";',
      '  }',
      '  // Next phase',
      '  return params.toString();',
      '}',
      ''
    ].join('\n');

    const { formatted, violations } = formatSource('sample.ts', input);
    assert.equal(violations.length, 1);
    assert.equal(violations[0].line, 8);
    assert.ok(formatted.includes('  if (a) params.set("a", a);\n  if (b) params.set("b", b);\n'));
    assert.ok(formatted.includes('  }\n\n  // Next phase\n  return params.toString();'));

    const second = formatSource('sample.ts', formatted);
    assert.equal(second.violations.length, 0);
    assert.equal(second.formatted, formatted);
  });

  it('enforces spacing after multi-line module-level control blocks', () => {
    const input = [
      'const ready = true;',
      'if (!ready) {',
      "  throw new Error('not_ready');",
      '}',
      'export const ok = ready;',
      ''
    ].join('\n');

    const { formatted, violations } = formatSource('module.ts', input);
    assert.equal(violations.length, 1);
    assert.equal(violations[0].line, 5);
    assert.ok(formatted.includes('}\n\nexport const ok = ready;'));
  });

  it('skips same-line statements after a closing brace to preserve multiline template literals', () => {
    const input = [
      'export function sameLine(flag: boolean) {',
      '  if (flag) {',
      '    return "early";',
      '  } const value = `a',
      'b`;',
      '  return value;',
      '}',
      ''
    ].join('\n');

    const { formatted, violations } = formatSource('same-line.ts', input);
    assert.equal(violations.length, 0);
    assert.equal(formatted, input);
  });

  it('separates JSX heading, form, and conditional regions while keeping label with input', () => {
    const input = [
      'export function View({ error }: { error: string }) {',
      '  return (',
      '    <main>',
      '      <h1>Title</h1>',
      '      <form>',
      '        <label htmlFor="u">URL</label>',
      '        <input id="u" />',
      '      </form>',
      '      <span>Summary</span>',
      '      {error ? (',
      '        <div>{error}</div>',
      '      ) : null}',
      '      <div>Results</div>',
      '    </main>',
      '  );',
      '}',
      ''
    ].join('\n');

    const { formatted, violations } = formatSource('sample.tsx', input);
    assert.equal(violations.length, 4);
    assert.ok(formatted.includes('<h1>Title</h1>\n\n      <form>'));
    assert.ok(formatted.includes('<label htmlFor="u">URL</label>\n        <input id="u" />'));
    assert.ok(formatted.includes('</form>\n\n      <span>Summary</span>'));
    assert.ok(formatted.includes('<span>Summary</span>\n\n      {error ? ('));
    assert.ok(formatted.includes(') : null}\n\n      <div>Results</div>'));
  });
});
