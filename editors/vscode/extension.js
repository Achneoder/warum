// Starts `warum lsp` for the workspace, and asks it for a line's story on
// request. All logic lives in the server; see
// docs/adr/0011-show-reasons-in-the-editor-over-lsp.md and
// docs/adr/0020-ask-for-a-line-s-story-in-the-editor.md.
const vscode = require("vscode");
const { LanguageClient } = require("vscode-languageclient/node");

// Stories are shown as read-only documents of this scheme.
const STORY_SCHEME = "warum-story";

let client;
const stories = new Map(); // document URI → story text
let asked = 0;

async function activate(context) {
  context.subscriptions.push(
    vscode.workspace.registerTextDocumentContentProvider(STORY_SCHEME, {
      provideTextDocumentContent: (uri) => stories.get(uri.toString()) || "",
    }),
    vscode.workspace.onDidCloseTextDocument((doc) => {
      if (doc.uri.scheme === STORY_SCHEME) stories.delete(doc.uri.toString());
    }),
    vscode.commands.registerCommand("warum.explainLine", explainLine),
  );

  const command =
    vscode.workspace.getConfiguration("warum").get("path") || "warum";
  client = new LanguageClient(
    "warum",
    "warum",
    { command, args: ["lsp"] },
    { documentSelector: [{ scheme: "file" }] },
  );
  try {
    await client.start();
  } catch (err) {
    client = undefined;
    vscode.window.showWarningMessage(
      `warum: could not start "${command} lsp" (${err.message}). Install warum or set warum.path.`,
    );
  }
}

// explainLine shows the story of the line under the cursor beside the
// editor, as `warum <path>:<line>` prints it.
async function explainLine() {
  const editor = vscode.window.activeTextEditor;
  if (!editor || editor.document.uri.scheme !== "file") {
    vscode.window.showInformationMessage(
      "warum: open a file of the workspace and put the cursor on a line.",
    );
    return;
  }
  if (!client || !client.isRunning()) {
    vscode.window.showWarningMessage(
      "warum is not running. Install warum or set warum.path, then reload the window.",
    );
    return;
  }
  const caps = client.initializeResult && client.initializeResult.capabilities;
  if (!(caps && caps.experimental && caps.experimental.warumStory)) {
    vscode.window.showWarningMessage(
      "warum: this version of warum cannot tell a line's story in the editor. Update warum.",
    );
    return;
  }
  const line = editor.selection.active.line;
  let story;
  try {
    story = await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: `warum: reading the history of line ${line + 1}…`,
        cancellable: true,
      },
      (_progress, token) =>
        client.sendRequest(
          "warum/story",
          {
            textDocument: {
              uri: client.code2ProtocolConverter.asUri(editor.document.uri),
            },
            position: { line, character: 0 },
          },
          token,
        ),
    );
  } catch (err) {
    if (!isCancellation(err)) {
      vscode.window.showWarningMessage(`warum: ${err.message}`);
    }
    return;
  }
  if (!story) return; // cancelled before an answer came

  asked++;
  const uri = vscode.Uri.from({
    scheme: STORY_SCHEME,
    path: `/${story.path}:${story.line}`,
    query: String(asked),
  });
  stories.set(uri.toString(), story.text);
  const doc = await vscode.languages.setTextDocumentLanguage(
    await vscode.workspace.openTextDocument(uri),
    "plaintext",
  );
  await vscode.window.showTextDocument(doc, {
    viewColumn: vscode.ViewColumn.Beside,
    preview: true,
  });
}

// isCancellation tells a request the user cancelled from one that failed.
function isCancellation(err) {
  return (
    !!err &&
    (err.code === -32800 ||
      err.name === "Canceled" ||
      err.message === "Canceled")
  );
}

function deactivate() {
  return client ? client.stop() : undefined;
}

module.exports = { activate, deactivate, explainLine, STORY_SCHEME };
