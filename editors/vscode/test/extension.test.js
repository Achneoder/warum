// Runs extension.js against stand-ins for the VS Code API and the language
// client, to check what the command asks the server and what it shows.
const { test, beforeEach } = require("node:test");
const assert = require("node:assert/strict");
const Module = require("node:module");

let shown; // messages shown to the user
let opened; // documents shown beside the editor
let requests; // requests sent to the server
let answer; // what the server answers: a value, or a function that throws
let running;
let capabilities;
let editor;
let input; // what the user types in the input box; undefined for Escape
let choose; // the action the user picks in a message
let whileTyping; // what happens while the input box is open

const vscode = {
  window: {
    get activeTextEditor() {
      return editor;
    },
    showInformationMessage: async (m, ...actions) => {
      shown.push(actions.length ? `${m} [${actions.join(", ")}]` : m);
      return choose;
    },
    showInputBox: async (options) => {
      shown.push(`input: ${options.title}`);
      if (whileTyping) whileTyping();
      return input;
    },
    showWarningMessage: (m) => shown.push(m),
    withProgress: (_options, task) =>
      task({}, { isCancellationRequested: false }),
    showTextDocument: async (doc, options) => opened.push({ doc, options }),
  },
  workspace: {
    getConfiguration: () => ({ get: () => undefined }),
    registerTextDocumentContentProvider: (scheme, provider) => {
      vscode.provider = provider;
      return { dispose() {} };
    },
    onDidCloseTextDocument: (listener) => {
      vscode.onClose = listener;
      return { dispose() {} };
    },
    openTextDocument: async (uri) => ({
      uri,
      text: vscode.provider.provideTextDocumentContent(uri),
    }),
  },
  commands: { registerCommand: () => ({ dispose() {} }) },
  languages: {
    registerCodeLensProvider: () => ({ dispose() {} }),
    setTextDocumentLanguage: async (doc, language) => ({ ...doc, language }),
  },
  CodeLens: class {
    constructor(range, command) {
      Object.assign(this, { range, command });
    }
  },
  Range: class {
    constructor(...args) {
      this.args = args;
    }
  },
  Uri: {
    parse: (s) => ({ parsed: s }),
    from: (parts) => ({
      ...parts,
      toString: () => `${parts.scheme}:${parts.path}?${parts.query}`,
    }),
  },
  ProgressLocation: { Notification: 15 },
  ViewColumn: { Beside: -2 },
};

class LanguageClient {
  constructor() {
    this.code2ProtocolConverter = { asUri: (uri) => `file://${uri.path}` };
  }
  async start() {
    this.initializeResult = { capabilities };
  }
  isRunning() {
    return running;
  }
  async sendRequest(method, params) {
    requests.push({ method, params });
    return typeof answer === "function" ? answer() : answer;
  }
}

const load = Module._load;
Module._load = function (request, ...rest) {
  if (request === "vscode") return vscode;
  if (request === "vscode-languageclient/node") return { LanguageClient };
  return load.call(this, request, ...rest);
};
const extension = require("../extension.js");

function editorAt(path, line, scheme = "file", endLine = line, endChar = 0) {
  return {
    document: { uri: { scheme, path }, version: 1, isClosed: false },
    selection: {
      active: { line },
      start: { line, character: 0 },
      end: { line: endLine, character: endChar },
    },
  };
}

beforeEach(async () => {
  shown = [];
  opened = [];
  requests = [];
  running = true;
  capabilities = { experimental: { warumStory: true } };
  answer = { path: "src/tax.go", line: 12, text: "the story" };
  editor = editorAt("/repo/src/tax.go", 11);
  input = "";
  choose = undefined;
  whileTyping = undefined;
  await extension.activate({ subscriptions: [] });
});

test("asks the server for the story of the line under the cursor and shows it beside the editor", async () => {
  await extension.explainLine();
  assert.deepEqual(requests, [
    {
      method: "warum/story",
      params: {
        textDocument: { uri: "file:///repo/src/tax.go" },
        position: { line: 11, character: 0 },
      },
    },
  ]);
  assert.equal(opened.length, 1);
  assert.equal(opened[0].doc.text, "the story");
  assert.equal(opened[0].doc.language, "plaintext");
  assert.equal(opened[0].doc.uri.scheme, extension.STORY_SCHEME);
  assert.equal(opened[0].doc.uri.path, "/src/tax.go:12");
  assert.equal(opened[0].options.viewColumn, vscode.ViewColumn.Beside);
  assert.deepEqual(shown, []);
});

test("forgets a story when its document is closed", async () => {
  await extension.explainLine();
  const { uri } = opened[0].doc;
  vscode.onClose({ uri });
  assert.equal(vscode.provider.provideTextDocumentContent(uri), "");
});

test("shows what the server says when it cannot tell the story", async () => {
  answer = () => {
    throw Object.assign(new Error("This line has unsaved changes"), {
      code: -32803,
    });
  };
  await extension.explainLine();
  assert.deepEqual(shown, ["warum: This line has unsaved changes"]);
  assert.equal(opened.length, 0);
});

test("says nothing when the user cancelled", async () => {
  answer = () => {
    throw Object.assign(new Error("cancelled"), { code: -32800 });
  };
  await extension.explainLine();
  assert.deepEqual(shown, []);
  assert.equal(opened.length, 0);
});

test("asks nothing for documents that are not files", async () => {
  editor = editorAt("Untitled-1", 0, "untitled");
  await extension.explainLine();
  editor = undefined;
  await extension.explainLine();
  assert.equal(requests.length, 0);
  assert.equal(shown.length, 2);
});

test("asks nothing when the server is not running or too old", async () => {
  running = false;
  await extension.explainLine();
  running = true;
  capabilities = {};
  await extension.activate({ subscriptions: [] });
  await extension.explainLine();
  assert.equal(requests.length, 0);
  assert.equal(shown.length, 2);
  assert.match(shown[1], /Update warum/);
});

test("records the selected lines with the words typed and offers to open the record", async () => {
  capabilities = { experimental: { warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  editor = editorAt("/repo/src/tax.go", 3, "file", 6, 0);
  input = "Per line, like the tax authority.";
  answer = {
    id: "k3xq7mfa",
    file: ".warum/k3xq7mfa.md",
    uri: "file:///repo/.warum/k3xq7mfa.md",
    notes: ["A note."],
  };
  choose = "Open";
  await extension.recordLines();
  assert.deepEqual(requests, [
    {
      method: "warum/record",
      params: {
        textDocument: { uri: "file:///repo/src/tax.go" },
        range: {
          start: { line: 3, character: 0 },
          end: { line: 6, character: 0 },
        },
        reason: "Per line, like the tax authority.",
      },
    },
  ]);
  assert.equal(shown.length, 2);
  assert.match(shown[1], /recorded \.warum\/k3xq7mfa\.md\. A note\. Commit it/);
  assert.deepEqual(opened, [
    {
      doc: { parsed: "file:///repo/.warum/k3xq7mfa.md" },
      options: undefined,
    },
  ]);
});

test("records nothing when the user presses Escape, and quotes the commit for an empty reason", async () => {
  capabilities = { experimental: { warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  input = undefined;
  await extension.recordLines();
  assert.equal(requests.length, 0);

  input = "";
  answer = { id: "k3xq7mfa", file: ".warum/k3xq7mfa.md", uri: "file:///x" };
  await extension.recordLines();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].params.reason, "");
  assert.equal(opened.length, 0);
});

test("shows what the server says when it cannot record", async () => {
  capabilities = { experimental: { warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  answer = () => {
    throw Object.assign(new Error("These lines have unsaved changes."), {
      code: -32803,
    });
  };
  await extension.recordLines();
  assert.deepEqual(shown.slice(1), [
    "warum: These lines have unsaved changes.",
  ]);
});

test("a story offers to record its line, for the file and line it was asked for", async () => {
  capabilities = { experimental: { warumStory: true, warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  await extension.explainLine();
  const lenses = extension.storyLenses(opened[0].doc);
  assert.equal(lenses.length, 1);
  assert.equal(lenses[0].command.command, "warum.recordLines");

  editor = undefined; // the story, not a file, has the focus
  answer = { id: "k3xq7mfa", file: ".warum/k3xq7mfa.md", uri: "file:///x" };
  await extension.recordLines(...lenses[0].command.arguments);
  assert.deepEqual(requests[1].params.range, {
    start: { line: 11, character: 0 },
    end: { line: 11, character: 0 },
  });
  assert.equal(requests[1].params.textDocument.uri, "file:///repo/src/tax.go");
});

test("offers no recording when the server cannot record", async () => {
  await extension.explainLine();
  assert.deepEqual(extension.storyLenses(opened[0].doc), []);
  await extension.recordLines();
  assert.equal(requests.length, 1); // the story only
  assert.match(shown[0], /cannot record a reason.*Update warum/);
});

test("a context-menu call, which passes the file's URI, records the selection", async () => {
  capabilities = { experimental: { warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  await extension.recordLines({ scheme: "file", path: "/repo/src/tax.go" });
  assert.equal(requests[0].params.range.start.line, 11);
});

test("records nothing when the file was edited while the reason was typed", async () => {
  capabilities = { experimental: { warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  whileTyping = () => editor.document.version++;
  await extension.recordLines();
  assert.equal(requests.length, 0);
  assert.match(shown[1], /changed meanwhile; select the lines again/);
});

test("a story's link records nothing once its file was edited or closed", async () => {
  capabilities = { experimental: { warumStory: true, warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  await extension.explainLine();
  const [lens] = extension.storyLenses(opened[0].doc);
  const source = editor.document;

  source.version++;
  await extension.recordLines(...lens.command.arguments);
  source.version--;
  source.isClosed = true;
  await extension.recordLines(...lens.command.arguments);
  assert.equal(requests.length, 1); // the story only
  assert.equal(
    shown.filter((m) => /ask for the story again/.test(m)).length,
    2,
  );
});

test("a story's link records nothing if the file was edited while the story was told", async () => {
  capabilities = { experimental: { warumStory: true, warumRecord: true } };
  await extension.activate({ subscriptions: [] });
  const told = answer;
  answer = () => {
    editor.document.version++; // lines inserted above while waiting
    return told;
  };
  await extension.explainLine();
  const [lens] = extension.storyLenses(opened[0].doc);
  await extension.recordLines(...lens.command.arguments);
  assert.equal(requests.length, 1); // the story only
  assert.match(shown.at(-1), /ask for the story again/);
});
