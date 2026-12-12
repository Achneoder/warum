package lsp

// The subset of LSP types the server reads and writes.

type initializeParams struct {
	RootURI          *string `json:"rootUri"`
	RootPath         *string `json:"rootPath"`
	WorkspaceFolders []struct {
		URI string `json:"uri"`
	} `json:"workspaceFolders"`
	Capabilities struct {
		TextDocument struct {
			Hover struct {
				ContentFormat []string `json:"contentFormat"`
			} `json:"hover"`
		} `json:"textDocument"`
	} `json:"capabilities"`
}

// ContentFormats returns the hover formats the client accepts.
func (p initializeParams) ContentFormats() []string {
	return p.Capabilities.TextDocument.Hover.ContentFormat
}

// folders returns the workspace's directories: its folders, or else its
// root.
func (p initializeParams) folders() []string {
	var out []string
	for _, f := range p.WorkspaceFolders {
		if dir := pathFromURI(f.URI); dir != "" {
			out = append(out, dir)
		}
	}
	if len(out) == 0 && p.RootURI != nil {
		if dir := pathFromURI(*p.RootURI); dir != "" {
			out = append(out, dir)
		}
	}
	if len(out) == 0 && p.RootPath != nil && *p.RootPath != "" {
		out = append(out, *p.RootPath)
	}
	return out
}

type textDocumentIdentifier struct {
	URI string `json:"uri"`
}

type documentParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
}

type didOpenParams struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
		Text    string `json:"text"`
	} `json:"textDocument"`
}

type didChangeParams struct {
	TextDocument struct {
		URI     string `json:"uri"`
		Version int    `json:"version"`
	} `json:"textDocument"`
	ContentChanges []struct {
		// Range is set for incremental changes, which this server does not
		// ask for; such changes are ignored.
		Range *lspRange `json:"range,omitempty"`
		Text  string    `json:"text"`
	} `json:"contentChanges"`
}

type hoverParams struct {
	TextDocument textDocumentIdentifier `json:"textDocument"`
	Position     position               `json:"position"`
}

type position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type lspRange struct {
	Start position `json:"start"`
	End   position `json:"end"`
}

type diagnostic struct {
	Range    lspRange `json:"range"`
	Severity int      `json:"severity"`
	Code     string   `json:"code,omitempty"`
	Source   string   `json:"source"`
	Message  string   `json:"message"`
}

const (
	severityWarning = 2
	severityHint    = 4
)

type markupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

type hover struct {
	Contents markupContent `json:"contents"`
	Range    *lspRange     `json:"range,omitempty"`
}
