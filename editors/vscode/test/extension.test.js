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

const vscode = {
  window: {
    get activeTextEditor() {
      return editor;
    },
    showInformationMessage: (m) => shown.push(m),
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
    setTextDocumentLanguage: async (doc, language) => ({ ...doc, language }),
  },
  Uri: {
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

function editorAt(path, line, scheme = "file") {
  return {
    document: { uri: { scheme, path } },
    selection: { active: { line } },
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
