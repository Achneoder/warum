# warum for VS Code

Shows the reasons recorded with [warum](https://github.com/Achneoder/warum) while you
read and edit code: on hover, as a hint on code that has a recorded reason, and as a
warning when an edit changes or removes such code. Right-click a line and choose
**warum: Why Is This Line Here?** to see its story beside the code: the commit that gave
the line its meaning, its pull request, review discussion and linked issues, also in
repositories without recorded reasons.

The extension only starts `warum lsp`. Install `warum` first:

```sh
go install github.com/Achneoder/warum/cmd/warum@latest
```

If `warum` is not on the `PATH` VS Code sees, set `warum.path` in your user settings.
The extension does not run in untrusted workspaces.

To build the extension package yourself:

```sh
npm ci
npm run package
code --install-extension warum-*.vsix
```
