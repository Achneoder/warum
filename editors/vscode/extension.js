// Starts `warum lsp` for the workspace. All logic lives in the server; see
// docs/adr/0011-show-reasons-in-the-editor-over-lsp.md.
const vscode = require("vscode");
const { LanguageClient } = require("vscode-languageclient/node");

let client;

async function activate() {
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

function deactivate() {
  return client ? client.stop() : undefined;
}

module.exports = { activate, deactivate };
