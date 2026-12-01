import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { extname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

export type Violation = {
  file: string;
  line: number;
  reason: string;
};

const HEADING_TAGS = new Set(['h1', 'h2', 'h3', 'h4', 'h5', 'h6']);
const LANDMARK_TAGS = new Set(['form', 'section', 'header', 'nav', 'main', 'aside', 'footer', 'table']);
const CONTROL_TAGS = new Set(['input', 'select', 'textarea', 'button']);
const VERBATIM_PARENT_TAGS = new Set(['pre', 'code', 'textarea', 'script', 'style', 'label']);

function isControlFlowStatement(stmt: ts.Statement): boolean {
  return (
    ts.isIfStatement(stmt) ||
    ts.isForStatement(stmt) ||
    ts.isForInStatement(stmt) ||
    ts.isForOfStatement(stmt) ||
    ts.isWhileStatement(stmt) ||
    ts.isDoStatement(stmt) ||
    ts.isSwitchStatement(stmt) ||
    ts.isTryStatement(stmt)
  );
}

function jsxTagName(node: ts.JsxChild, sf: ts.SourceFile): string | null {
  if (ts.isJsxElement(node)) {
    return node.openingElement.tagName.getText(sf);
  }

  if (ts.isJsxSelfClosingElement(node)) {
    return node.tagName.getText(sf);
  }

  return null;
}

function isConditionalJsxExpression(node: ts.JsxChild, sf: ts.SourceFile): boolean {
  if (!ts.isJsxExpression(node) || !node.expression) {
    return false;
  }

  const expr = node.expression;
  const isConditional =
    ts.isConditionalExpression(expr) ||
    (ts.isBinaryExpression(expr) && expr.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken);
  if (!isConditional) {
    return false;
  }

  const startLine = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line;
  const endLine = sf.getLineAndCharacterOfPosition(node.getEnd()).line;

  return endLine > startLine;
}

function isWhitespaceJsxText(node: ts.JsxChild): boolean {
  return ts.isJsxText(node) && node.getText().trim() === '';
}

function targetStartLine(text: string, sf: ts.SourceFile, node: ts.Node, prevEndLine: number): number {
  let targetLine = sf.getLineAndCharacterOfPosition(node.getStart(sf)).line;
  const comments = ts.getLeadingCommentRanges(text, node.pos) ?? [];

  for (const comment of comments) {
    const commentLine = sf.getLineAndCharacterOfPosition(comment.pos).line;
    if (commentLine > prevEndLine && commentLine < targetLine) {
      targetLine = commentLine;
    }
  }

  return targetLine;
}

export function formatSource(filename: string, text: string): { formatted: string; violations: Violation[] } {
  const scriptKind = filename.endsWith('.tsx') ? ts.ScriptKind.TSX : ts.ScriptKind.TS;
  const sf = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true, scriptKind);
  const insertLines = new Map<number, string>();

  const checkStatements = (statements: ts.NodeArray<ts.Statement>) => {
    for (let i = 0; i + 1 < statements.length; i++) {
      const prev = statements[i];
      const next = statements[i + 1];
      if (!isControlFlowStatement(prev)) {
        continue;
      }

      const prevStartLine = sf.getLineAndCharacterOfPosition(prev.getStart(sf)).line;
      const prevEndLine = sf.getLineAndCharacterOfPosition(prev.getEnd()).line;
      if (prevEndLine <= prevStartLine) {
        continue;
      }

      const nextLine = targetStartLine(text, sf, next, prevEndLine);
      if (nextLine <= prevEndLine) {
        continue;
      }

      if (nextLine - prevEndLine < 2) {
        insertLines.set(prevEndLine + 1, 'after control-flow block');
      }
    }
  };

  const checkJsxChildren = (children: ts.NodeArray<ts.JsxChild>, parentTag: string | null) => {
    if (parentTag && VERBATIM_PARENT_TAGS.has(parentTag.toLowerCase())) {
      return;
    }

    const meaningful = children.filter((child) => !isWhitespaceJsxText(child));
    for (let i = 0; i + 1 < meaningful.length; i++) {
      const prev = meaningful[i];
      const next = meaningful[i + 1];
      const prevEndLine = sf.getLineAndCharacterOfPosition(prev.getEnd()).line;
      const nextLine = targetStartLine(text, sf, next, prevEndLine);
      if (nextLine <= prevEndLine) {
        continue;
      }

      const prevTag = jsxTagName(prev, sf)?.toLowerCase() ?? null;
      const nextTag = jsxTagName(next, sf)?.toLowerCase() ?? null;
      if (prevTag === 'label' && nextTag && CONTROL_TAGS.has(nextTag)) {
        continue;
      }

      let reason = '';
      if (prevTag && HEADING_TAGS.has(prevTag)) {
        reason = 'after heading element';
      } else if ((prevTag && LANDMARK_TAGS.has(prevTag)) || (nextTag && LANDMARK_TAGS.has(nextTag))) {
        reason = 'around form or landmark region';
      } else if (isConditionalJsxExpression(prev, sf)) {
        reason = 'after conditional markup block';
      } else if (isConditionalJsxExpression(next, sf)) {
        reason = 'before conditional markup block';
      }

      if (reason && nextLine - prevEndLine < 2) {
        insertLines.set(prevEndLine + 1, reason);
      }
    }
  };

  const visit = (node: ts.Node) => {
    if (ts.isSourceFile(node) || ts.isBlock(node) || ts.isCaseClause(node) || ts.isDefaultClause(node)) {
      checkStatements(node.statements);
    } else if (ts.isJsxElement(node)) {
      checkJsxChildren(node.children, node.openingElement.tagName.getText(sf));
    } else if (ts.isJsxFragment(node)) {
      checkJsxChildren(node.children, null);
    }

    ts.forEachChild(node, visit);
  };

  visit(sf);

  if (insertLines.size === 0) {
    return { formatted: text, violations: [] };
  }

  const lineStarts = sf.getLineStarts();
  const sortedZeroBasedLines = Array.from(insertLines.keys()).sort((a, b) => a - b);
  const violations: Violation[] = sortedZeroBasedLines.map((zeroLine) => ({
    file: filename,
    line: zeroLine + 1,
    reason: insertLines.get(zeroLine) ?? 'semantic spacing'
  }));

  let formatted = text;
  for (let i = sortedZeroBasedLines.length - 1; i >= 0; i--) {
    const zeroLine = sortedZeroBasedLines[i];
    const offset = lineStarts[zeroLine];
    if (offset !== undefined) {
      formatted = `${formatted.slice(0, offset)}\n${formatted.slice(offset)}`;
    }
  }

  return { formatted, violations };
}

function collectFiles(roots: string[]): string[] {
  const results: string[] = [];

  const walk = (target: string) => {
    const stats = statSync(target);
    if (!stats.isDirectory()) {
      const ext = extname(target);
      if (ext === '.ts' || ext === '.tsx') {
        results.push(target);
      }

      return;
    }

    for (const entry of readdirSync(target)) {
      if (entry === 'node_modules' || entry === 'dist' || entry === '.git') {
        continue;
      }

      walk(join(target, entry));
    }
  };

  for (const root of roots) {
    walk(root);
  }

  return results.sort();
}

if (process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1])) {
  const args = process.argv.slice(2);
  const writeMode = args.includes('--write');
  const targets = args.filter((arg) => !arg.startsWith('--'));
  const roots = targets.length > 0 ? targets : ['src', 'scripts', 'vite.config.ts'];
  const files = collectFiles(roots);
  const allViolations: Violation[] = [];

  for (const file of files) {
    const rel = relative(process.cwd(), file);
    const source = readFileSync(file, 'utf8');
    const { formatted, violations } = formatSource(rel, source);
    if (violations.length === 0) {
      continue;
    }

    if (writeMode) {
      writeFileSync(file, formatted, 'utf8');
    } else {
      allViolations.push(...violations);
    }
  }

  if (!writeMode && allViolations.length > 0) {
    for (const v of allViolations) {
      console.error(`${v.file}:${v.line}: missing blank line (${v.reason})`);
    }

    process.exit(1);
  }
}
