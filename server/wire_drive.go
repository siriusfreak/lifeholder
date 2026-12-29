package server

import (
	"github.com/siriusfreak/lifeholder/internal/drive"
	mailport "github.com/siriusfreak/lifeholder/internal/mail/port"
)

// wireDrive builds the Drive folder watcher. google is the mail module's Google connection (used
// with CapDrive). sink is documents.Service.Upload with Source=drive and SourceRef as given, returning
// the document id and created flag; documents.ErrEmpty, ErrUnsupportedType and ErrTooLarge must be
// mapped to drive.ErrRejectedFile so such files are skipped instead of retried. The Drive API client
// is the gdrive plugin's (driveport.FolderLink, handed over in the component's Bind).
func wireDrive(d wireDeps, google mailport.GoogleTokens, sink drive.DocumentSink) (*drive.Module, error) {
	cfg, err := drive.LoadConfig(d.Getenv)
	if err != nil {
		return nil, err
	}
	return drive.New(cfg, drive.Deps{DB: d.Pools.ForModule(), Publisher: d.Publisher, Jobs: d.Jobs, Tokens: drive.MailTokens(google),
		Sink: sink, Clock: clockFunc(d.Now), Logger: d.Logger})
}
