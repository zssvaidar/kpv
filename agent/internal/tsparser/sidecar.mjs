// kpv's TypeScript parser sidecar (#39).
//
// internal/tsparser sends acorn.mjs (acorn, copied in by `pnpm generate`),
// a newline and this file to `node --input-type=module -` on stdin, followed by
// one line, kpv_parse("<the source in base64>"). The three are one ES module,
// so `parse` below is acorn's. kpv_parse strips the source's TypeScript types
// with Node's own module.stripTypeScriptTypes in strip mode, which keeps every
// offset, parses what is left with acorn, never runs it, and writes one parser
// contract document (schema/parser.schema.json) to stdout. The patterns it
// recognizes are in this package's CLAUDE.md. It reads no file and imports
// only node: built-ins; it defines functions and runs nothing until the call.

/* global parse */

import { Buffer } from 'node:buffer';
import { stripTypeScriptTypes } from 'node:module';
import process from 'node:process';
import { TextDecoder } from 'node:util';

const kpvClient = '@confluentinc/kafka-javascript';
const kpvNoClient =
  'No @confluentinc/kafka-javascript consumer or producer was recognized.';
// The ASCII whitespace a region is trimmed of: space, tab, CR, LF, form feed.
const kpvWhitespace = new Set([0x20, 0x09, 0x0d, 0x0a, 0x0c]);

/** Parse the base64 source and write the contract document to stdout. */
export function kpv_parse(encoded) {
  let source = Buffer.alloc(0);
  let result;
  try {
    source = Buffer.from(encoded, 'base64');
    result = kpvParse(source);
  } catch (error) {
    // A RangeError from nesting deep enough to exhaust the stack included.
    result = kpvUnparseable(
      source,
      `Node could not parse this file (${kpvErrorName(error)}).`,
    );
  }
  process.stdout.write(JSON.stringify(result) + '\n');
}

function kpvErrorName(error) {
  return error !== null && typeof error === 'object' && error.name
    ? String(error.name)
    : 'Error';
}

function kpvParse(source) {
  const text = new TextDecoder('utf-8', {
    fatal: true,
    ignoreBOM: true,
  }).decode(source);
  // A byte-order mark is one UTF-16 unit; a space keeps every offset, and the
  // BOM's 3 bytes stay in a region.
  const code = text.startsWith('﻿') ? ' ' + text.slice(1) : text;
  let stripped;
  try {
    stripped = stripTypeScriptTypes(code, { mode: 'strip' });
  } catch (error) {
    // Anything else, such as the WebAssembly RuntimeError deep nesting
    // gives, is the generic answer in kpv_parse.
    if (!String(error?.code ?? '').endsWith('_TYPESCRIPT_SYNTAX')) throw error;
    return kpvUnparseable(source, kpvStripMessage(error));
  }
  if (stripped.length !== code.length) {
    return kpvUnparseable(
      source,
      'Stripping the TypeScript types moved the code, so its ranges cannot be kept.',
    );
  }
  let tree;
  try {
    tree = parse(stripped, {
      ecmaVersion: 'latest',
      sourceType: 'module',
      allowHashBang: true,
    });
  } catch (error) {
    if (error instanceof SyntaxError && error.loc) {
      const message = error.message.replace(/ \(\d+:\d+\)$/, '');
      return kpvUnparseable(source, `${message} (line ${error.loc.line})`);
    }
    throw error;
  }
  const offsets = kpvByteOffsets(text);
  const stages = new KpvAnalysis(tree).stages().map((stage) => ({
    type: stage.type,
    range: { start: offsets[stage.start], end: offsets[stage.end] },
    configuration: { topic: stage.topic },
  }));
  return kpvAnswer(source, stages);
}

// What stripTypeScriptTypes refuses: a non-erasable construct (enum,
// namespace, parameter property) or a syntax error, JSX among them. Its stack
// starts with ":<line>" when it names one.
function kpvStripMessage(error) {
  const message = String(error.message);
  const line = /^[^\n]*?:(\d+)\n/.exec(String(error.stack ?? ''));
  return line ? `${message} (line ${line[1]})` : message;
}

// offsets[i] is the UTF-8 byte offset of UTF-16 unit i of text; text is the
// whole source, so offsets[text.length] is its length in bytes.
function kpvByteOffsets(text) {
  const offsets = new Array(text.length + 1);
  let bytes = 0;
  for (let i = 0; i < text.length; i++) {
    offsets[i] = bytes;
    const unit = text.charCodeAt(i);
    if (unit < 0x80) {
      bytes += 1;
    } else if (unit < 0x800) {
      bytes += 2;
    } else if (unit >= 0xd800 && unit <= 0xdbff && i + 1 < text.length) {
      // A pair is 4 bytes; no range starts or ends between its two units.
      bytes += 4;
      i++;
      offsets[i] = bytes;
    } else {
      bytes += 3;
    }
  }
  offsets[text.length] = bytes;
  return offsets;
}

// The range of source[start:end] without its leading and trailing ASCII
// whitespace, or null when nothing is left.
function kpvTrimmed(source, start, end) {
  let left = start;
  let right = end;
  while (left < right && kpvWhitespace.has(source[left])) left++;
  while (right > left && kpvWhitespace.has(source[right - 1])) right--;
  return right > left ? { start: left, end: right } : null;
}

function kpvAnswer(source, stages) {
  stages.sort((a, b) => a.range.start - b.range.start);
  const regions = [];
  let position = 0;
  for (const stage of stages) {
    const gap = kpvTrimmed(source, position, stage.range.start);
    if (gap !== null) regions.push({ range: gap });
    position = stage.range.end;
  }
  const gap = kpvTrimmed(source, position, source.length);
  if (gap !== null) regions.push({ range: gap });
  return {
    contract: 1,
    status: 'parsed',
    stages,
    unrecognized: regions,
    warnings: stages.length ? [] : [{ message: kpvNoClient }],
  };
}

function kpvUnparseable(source, message) {
  const whole = kpvTrimmed(source, 0, source.length);
  return {
    contract: 1,
    status: 'unparseable',
    stages: [],
    unrecognized: whole === null ? [] : [{ range: whole }],
    warnings: [{ message }],
  };
}

// A scope: the module, a function (its parameters and body together, and a
// class static block), or a block (a block statement, a for head, a catch
// clause, a switch, a named function or class expression's own name). varScope
// is the nearest function or module scope, the one var declares in.
class KpvScope {
  constructor(kind, parent) {
    this.kind = kind;
    this.parent = parent;
    this.varScope = kind === 'block' ? parent.varScope : this;
    this.bindings = new Map();
  }

  bind(name, binding) {
    binding.scope = this;
    if (!this.bindings.has(name)) this.bindings.set(name, []);
    this.bindings.get(name).push(binding);
  }
}

// Every identifier a pattern binds or assigns, with the Property it is the
// value of when it sits directly in an object pattern. Iterative.
function kpvPatternNames(pattern) {
  const out = [];
  const stack = [{ node: pattern, property: null }];
  while (stack.length) {
    const { node, property } = stack.pop();
    if (!node) continue;
    switch (node.type) {
      case 'Identifier':
        out.push({ identifier: node, property });
        break;
      case 'ObjectPattern':
        for (const item of node.properties) {
          if (item.type === 'RestElement') {
            stack.push({ node: item.argument, property: null });
          } else {
            stack.push({ node: item.value, property: item });
          }
        }
        break;
      case 'ArrayPattern':
        for (const element of node.elements) {
          stack.push({ node: element, property: null });
        }
        break;
      case 'RestElement':
        stack.push({ node: node.argument, property: null });
        break;
      case 'AssignmentPattern':
        stack.push({ node: node.left, property: null });
        break;
      default:
        // A member expression is assigned to, not bound.
        break;
    }
  }
  return out;
}

function kpvIsFunction(node) {
  return (
    node.type === 'FunctionDeclaration' ||
    node.type === 'FunctionExpression' ||
    node.type === 'ArrowFunctionExpression'
  );
}

function kpvKeyName(property) {
  if (property.computed) return null;
  if (property.key.type === 'Identifier') return property.key.name;
  if (property.key.type === 'Literal' && typeof property.key.value === 'string')
    return property.key.value;
  return null;
}

function kpvPlainString(node) {
  return node && node.type === 'Literal' && typeof node.value === 'string'
    ? node.value
    : null;
}

// One walk over the tree recording, per scope, every binding of every name and
// every assignment to a name, then the stages. Iterative, so a deep tree does
// not recurse.
class KpvAnalysis {
  constructor(tree) {
    this.module = new KpvScope('module', null);
    this.statements = []; // [ExpressionStatement, its scope]
    this.writes = []; // [Identifier, its scope]
    this.walk(tree);
    for (const [identifier, scope] of this.writes) {
      const found = this.lookup(identifier.name, scope);
      if (found) for (const binding of found) binding.writes++;
    }
  }

  declare(scope, kind, pattern, declarator, extra) {
    for (const { identifier, property } of kpvPatternNames(pattern)) {
      scope.bind(identifier.name, {
        kind,
        identifier,
        property,
        declarator,
        writes: 0,
        ...extra,
      });
    }
  }

  // The children of node to walk, generically: every property that holds a
  // node or an array of nodes.
  static children(node) {
    const out = [];
    for (const key of Object.keys(node)) {
      if (key === 'type' || key === 'start' || key === 'end') continue;
      const value = node[key];
      if (Array.isArray(value)) {
        for (const item of value) {
          if (item && typeof item.type === 'string') out.push(item);
        }
      } else if (value && typeof value.type === 'string') {
        out.push(value);
      }
    }
    return out;
  }

  walk(tree) {
    const stack = [[tree, this.module]];
    const push = (node, scope) => {
      if (node) stack.push([node, scope]);
    };
    while (stack.length) {
      const [node, scope] = stack.pop();
      switch (node.type) {
        case 'Program':
          for (const child of node.body) push(child, scope);
          continue;
        case 'ImportDeclaration':
          for (const specifier of node.specifiers) {
            scope.bind(specifier.local.name, {
              kind: 'import',
              identifier: specifier.local,
              specifier,
              declaration: node,
              writes: 0,
            });
          }
          continue;
        case 'VariableDeclaration': {
          const target = node.kind === 'var' ? scope.varScope : scope;
          for (const declarator of node.declarations) {
            this.declare(target, node.kind, declarator.id, declarator);
            this.patternDefaults(declarator.id, scope, push);
            push(declarator.init, scope);
          }
          continue;
        }
        case 'FunctionDeclaration':
        case 'ClassDeclaration':
          if (node.id) this.declare(scope, 'other', node.id, null);
          break;
        case 'ExpressionStatement':
          this.statements.push([node, scope]);
          break;
        case 'AssignmentExpression':
          for (const { identifier } of kpvPatternNames(node.left)) {
            this.writes.push([identifier, scope]);
          }
          break;
        case 'UpdateExpression':
          if (node.argument.type === 'Identifier') {
            this.writes.push([node.argument, scope]);
          }
          break;
        case 'BlockStatement':
        case 'SwitchStatement':
        case 'ForStatement':
        case 'ForInStatement':
        case 'ForOfStatement': {
          const inner = new KpvScope('block', scope);
          if (
            (node.type === 'ForInStatement' ||
              node.type === 'ForOfStatement') &&
            node.left.type !== 'VariableDeclaration'
          ) {
            for (const { identifier } of kpvPatternNames(node.left)) {
              this.writes.push([identifier, scope]);
            }
          }
          const body = node.type === 'BlockStatement' ? node.body : null;
          for (const child of body ?? KpvAnalysis.children(node)) {
            push(child, inner);
          }
          continue;
        }
        case 'CatchClause': {
          const inner = new KpvScope('block', scope);
          if (node.param) {
            this.declare(inner, 'other', node.param, null);
            this.patternDefaults(node.param, inner, push);
          }
          for (const child of node.body.body) push(child, inner);
          continue;
        }
        case 'StaticBlock': {
          const inner = new KpvScope('function', scope);
          for (const child of node.body) push(child, inner);
          continue;
        }
        case 'ClassExpression':
          if (node.id) {
            const inner = new KpvScope('block', scope);
            this.declare(inner, 'other', node.id, null);
            for (const child of KpvAnalysis.children(node)) {
              if (child !== node.id) push(child, inner);
            }
            continue;
          }
          break;
        default:
          break;
      }
      if (kpvIsFunction(node)) {
        let outer = scope;
        if (node.type === 'FunctionExpression' && node.id) {
          outer = new KpvScope('block', scope);
          this.declare(outer, 'other', node.id, null);
        }
        const inner = new KpvScope('function', outer);
        for (const param of node.params) {
          this.declare(inner, 'other', param, null);
          this.patternDefaults(param, inner, push);
        }
        const body =
          node.body.type === 'BlockStatement' ? node.body.body : [node.body];
        for (const child of body) push(child, inner);
        continue;
      }
      for (const child of KpvAnalysis.children(node)) {
        if (
          node.type === 'FunctionDeclaration' ||
          node.type === 'ClassDeclaration'
        ) {
          if (child === node.id) continue;
        }
        push(child, scope);
      }
    }
  }

  // The expressions inside a pattern (defaults, computed keys) are walked
  // where the pattern is.
  patternDefaults(pattern, scope, push) {
    const stack = [pattern];
    while (stack.length) {
      const node = stack.pop();
      if (!node) continue;
      switch (node.type) {
        case 'ObjectPattern':
          for (const item of node.properties) {
            if (item.type === 'RestElement') stack.push(item.argument);
            else {
              if (item.computed) push(item.key, scope);
              stack.push(item.value);
            }
          }
          break;
        case 'ArrayPattern':
          stack.push(...node.elements);
          break;
        case 'RestElement':
          stack.push(node.argument);
          break;
        case 'AssignmentPattern':
          stack.push(node.left);
          push(node.right, scope);
          break;
        default:
          break;
      }
    }
  }

  // Every binding of name in the nearest scope from scope that binds it.
  lookup(name, scope) {
    for (let at = scope; at; at = at.parent) {
      const found = at.bindings.get(name);
      if (found) return found;
    }
    return null;
  }

  // The one binding name refers to from scope, or null when there is not
  // exactly one or it is ever assigned.
  single(name, scope) {
    const found = this.lookup(name, scope);
    if (!found || found.length !== 1 || found[0].writes !== 0) return null;
    return found[0];
  }

  // A const binding of a plain name, never assigned, declared in the body of
  // the function the use is in or at module level.
  constant(name, scope) {
    const binding = this.single(name, scope);
    if (
      !binding ||
      binding.kind !== 'const' ||
      binding.declarator.id !== binding.identifier ||
      (binding.scope.varScope !== scope.varScope &&
        binding.scope !== this.module)
    ) {
      return null;
    }
    return binding;
  }

  // Whether identifier is the KafkaJS named import of the client.
  isKafkaJS(identifier, scope) {
    if (identifier.type !== 'Identifier') return false;
    const binding = this.single(identifier.name, scope);
    return (
      binding !== null &&
      binding.kind === 'import' &&
      binding.declaration.source.value === kpvClient &&
      binding.specifier.type === 'ImportSpecifier' &&
      binding.specifier.imported.type === 'Identifier' &&
      binding.specifier.imported.name === 'KafkaJS'
    );
  }

  // Whether node is the Kafka constructor: KafkaJS.Kafka, or the name a
  // module-level const { Kafka } = KafkaJS binds.
  isKafka(node, scope) {
    if (node.type === 'MemberExpression') {
      return (
        !node.computed &&
        !node.optional &&
        node.property.type === 'Identifier' &&
        node.property.name === 'Kafka' &&
        this.isKafkaJS(node.object, scope)
      );
    }
    if (node.type !== 'Identifier') return false;
    const binding = this.single(node.name, scope);
    return (
      binding !== null &&
      binding.kind === 'const' &&
      binding.scope === this.module &&
      binding.declarator.id.type === 'ObjectPattern' &&
      binding.property !== null &&
      binding.declarator.id.properties.includes(binding.property) &&
      kpvKeyName(binding.property) === 'Kafka' &&
      binding.declarator.init !== null &&
      this.isKafkaJS(binding.declarator.init, this.module)
    );
  }

  // consumer or producer when name, used from scope, is a const initialized
  // with <k>.consumer(...) or <k>.producer(...), and <k> a const initialized
  // with new Kafka(...), else null.
  client(name, scope) {
    const binding = this.constant(name, scope);
    const init = binding?.declarator.init;
    if (
      !init ||
      init.type !== 'CallExpression' ||
      init.optional ||
      init.callee.type !== 'MemberExpression' ||
      init.callee.computed ||
      init.callee.optional ||
      init.callee.object.type !== 'Identifier' ||
      init.callee.property.type !== 'Identifier'
    ) {
      return null;
    }
    const method = init.callee.property.name;
    if (method !== 'consumer' && method !== 'producer') return null;
    const kafka = this.constant(init.callee.object.name, binding.scope);
    const created = kafka?.declarator.init;
    if (
      !created ||
      created.type !== 'NewExpression' ||
      !this.isKafka(created.callee, kafka.scope)
    ) {
      return null;
    }
    return method;
  }

  // The topic of subscribe({ topics: [<literal>] }) or
  // subscribe({ topic: <literal> }), else null.
  static subscribed(call) {
    if (call.arguments.length !== 1) return null;
    const options = call.arguments[0];
    if (options.type !== 'ObjectExpression' || options.properties.length !== 1)
      return null;
    const property = options.properties[0];
    if (
      property.type !== 'Property' ||
      property.kind !== 'init' ||
      property.method ||
      property.shorthand
    ) {
      return null;
    }
    const key = kpvKeyName(property);
    if (key === 'topic') return kpvPlainString(property.value);
    if (key !== 'topics' || property.value.type !== 'ArrayExpression')
      return null;
    const topics = property.value.elements;
    return topics.length === 1 ? kpvPlainString(topics[0]) : null;
  }

  // The topic of send({ topic: <literal>, ... }), else null.
  static sent(call) {
    if (call.arguments.length !== 1) return null;
    const options = call.arguments[0];
    if (options.type !== 'ObjectExpression') return null;
    let topic = null;
    for (const property of options.properties) {
      if (property.type !== 'Property' || property.computed) return null;
      if (kpvKeyName(property) !== 'topic') continue;
      if (
        topic !== null ||
        property.kind !== 'init' ||
        property.method ||
        property.shorthand
      )
        return null;
      topic = property.value;
    }
    return kpvPlainString(topic);
  }

  stages() {
    const out = [];
    for (const [statement, scope] of this.statements) {
      let call = statement.expression;
      if (call.type === 'AwaitExpression') call = call.argument;
      if (call.type !== 'CallExpression' || call.optional) continue;
      const callee = call.callee;
      if (
        callee.type !== 'MemberExpression' ||
        callee.computed ||
        callee.optional ||
        callee.object.type !== 'Identifier' ||
        callee.property.type !== 'Identifier'
      ) {
        continue;
      }
      const method = callee.property.name;
      let type;
      let topic;
      if (method === 'subscribe') {
        type = 'kafkaSource';
        topic = KpvAnalysis.subscribed(call);
        if (
          topic === null ||
          this.client(callee.object.name, scope) !== 'consumer'
        )
          continue;
      } else if (method === 'send') {
        type = 'kafkaDestination';
        topic = KpvAnalysis.sent(call);
        if (
          topic === null ||
          this.client(callee.object.name, scope) !== 'producer'
        )
          continue;
      } else {
        continue;
      }
      out.push({ type, start: statement.start, end: statement.end, topic });
    }
    return out;
  }
}
