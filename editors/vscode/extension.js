// Starts `warum lsp` for the workspace, and asks it for a line's story or
// to record why lines are there, on request. All logic lives in the
// server; see docs/adr/0011-show-reasons-in-the-editor-over-lsp.md,
// docs/adr/0020-ask-for-a-line-s-story-in-the-editor.md and
// docs/adr/0021-record-a-reason-from-the-editor.md.
const vscode = require("vscode");
const { LanguageClient } = require("vscode-languageclient/node");

// Stories are shown as read-only documents of this scheme.
const STORY_SCHEME = "warum-story";

let client;
// story document URI → { text, document, version, line }: the story, and
// the file's document, its version and the 0-based line it was asked for.
const stories = new Map();
let asked = 0;

async function activate(context) {
  context.subscriptions.push(
    vscode.workspace.registerTextDocumentContentProvider(STORY_SCHEME, {
      provideTextDocumentContent: (uri) => {
        const story = stories.get(uri.toString());
        return story ? story.text : "";
      },
    }),
    vscode.languages.registerCodeLensProvider(
      { scheme: STORY_SCHEME },
      { provideCodeLenses: storyLenses },
    ),
    vscode.workspace.onDidCloseTextDocument((doc) => {
      if (doc.uri.scheme === STORY_SCHEME) stories.delete(doc.uri.toString());
    }),
    vscode.commands.registerCommand("warum.explainLine", explainLine),
    vscode.commands.registerCommand("warum.recordLines", recordLines),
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
  if (!ready("warumStory", "tell a line's story")) return;
  // The line is numbered as the document is now: keep that version, so
  // that recording it later can tell whether the number still fits.
  const source = editor.document;
  const version = source.version;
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
  stories.set(uri.toString(), {
    text: story.text,
    document: source,
    version,
    line,
  });
  const doc = await vscode.languages.setTextDocumentLanguage(
    await vscode.workspace.openTextDocument(uri),
    "plaintext",
  );
  await vscode.window.showTextDocument(doc, {
    viewColumn: vscode.ViewColumn.Beside,
    preview: true,
  });
}

// recordLines records why the selected lines are there, in the person's
// own words or, given none, quoting the commit that introduced them, as
// `warum confirm` does. From a story's lens, at names the story; its line
// is recorded only if the file is as it was when the story was told.
async function recordLines(at) {
  let target;
  const story = at && typeof at.story === "string" && stories.get(at.story);
  if (story) {
    const pos = { line: story.line, character: 0 };
    target = {
      document: story.document,
      version: story.version,
      changed:
        "the file changed since its story was told; ask for the story again.",
      range: { start: pos, end: pos },
    };
  } else {
    const editor = vscode.window.activeTextEditor;
    if (!editor || editor.document.uri.scheme !== "file") {
      vscode.window.showInformationMessage(
        "warum: open a file of the workspace and select the lines.",
      );
      return;
    }
    const { start, end } = editor.selection;
    target = {
      document: editor.document,
      version: editor.document.version,
      changed: "the file changed meanwhile; select the lines again.",
      range: {
        start: { line: start.line, character: start.character },
        end: { line: end.line, character: end.character },
      },
    };
  }
  if (!ready("warumRecord", "record a reason from the editor")) return;

  const reason = await vscode.window.showInputBox({
    title: "warum: why are these lines here?",
    prompt:
      "Your reason, saved in .warum/ next to the code. Leave it empty to quote the commit that introduced the lines.",
    placeHolder: "Leave empty to quote the commit",
    ignoreFocusOut: true,
  });
  if (reason === undefined) return; // Escape
  // The lines are numbered as the editor showed them; an edit since, even
  // while the box was open, would move another line under the numbers.
  if (target.document.isClosed || target.document.version !== target.version) {
    vscode.window.showWarningMessage(`warum: ${target.changed}`);
    return;
  }

  let recorded;
  try {
    recorded = await vscode.window.withProgress(
      {
        location: vscode.ProgressLocation.Notification,
        title: "warum: recording the reason…",
        cancellable: true,
      },
      (_progress, token) =>
        client.sendRequest(
          "warum/record",
          {
            textDocument: {
              uri: client.code2ProtocolConverter.asUri(target.document.uri),
            },
            range: target.range,
            reason,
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
  if (!recorded) return;

  const notes = (recorded.notes || []).map((n) => ` ${n}`).join("");
  const choice = await vscode.window.showInformationMessage(
    `warum: recorded ${recorded.file}.${notes} Commit it so everyone sees it.`,
    "Open",
  );
  if (choice === "Open" && recorded.uri) {
    await vscode.window.showTextDocument(vscode.Uri.parse(recorded.uri));
  }
}

// storyLenses offers, at the top of a story, to record it as the reason.
function storyLenses(doc) {
  const story = stories.get(doc.uri.toString());
  if (!story || !supports("warumRecord")) return [];
  return [
    new vscode.CodeLens(new vscode.Range(0, 0, 0, 0), {
      title: "Record why this line is here…",
      command: "warum.recordLines",
      arguments: [{ story: doc.uri.toString() }],
    }),
  ];
}

// ready tells whether the server runs and can do what is asked, and says
// why not otherwise.
function ready(capability, what) {
  if (!client || !client.isRunning()) {
    vscode.window.showWarningMessage(
      "warum is not running. Install warum or set warum.path, then reload the window.",
    );
    return false;
  }
  if (!supports(capability)) {
    vscode.window.showWarningMessage(
      `warum: this version of warum cannot ${what}. Update warum.`,
    );
    return false;
  }
  return true;
}

function supports(capability) {
  const caps =
    client && client.initializeResult && client.initializeResult.capabilities;
  return !!(caps && caps.experimental && caps.experimental[capability]);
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

module.exports = {
  activate,
  deactivate,
  explainLine,
  recordLines,
  storyLenses,
  STORY_SCHEME,
};
