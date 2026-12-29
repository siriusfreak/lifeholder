package documents

import (
	"context"

	"github.com/jackc/pgx/v5"

	tasksport "github.com/siriusfreak/lifeholder/internal/tasks/port"
	"github.com/siriusfreak/lifeholder/sdk/crypto"
	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The paper work of §9.49-§9.51 (password-protected PDFs, clean-up after scanning, GiroCode)
// needs a few ports more than the core module; main binds them with Module.UsePaper once the tasks
// module exists. Without them the module works as before: no passwords are stored or tried, no
// to-dos are made, and the GiroCode backfill does not fan out.

// Sealer seals and opens the stored PDF passwords (crypto.Sealer).
type Sealer interface {
	Seal(plaintext []byte, ad crypto.AD) (string, error)
	Open(sealed string, ad crypto.AD) ([]byte, error)
}

// Tasks creates and closes the owner's to-dos (tasks/port).
type Tasks interface {
	tasksport.Creator
	tasksport.Closer
}

// SenderSource names who sent a document, for matching stored PDF passwords to it: the mail
// sender of an attachment. It runs in the document owner's scope (tx); "" when unknown.
type SenderSource interface {
	Sender(ctx context.Context, tx pgx.Tx, doc RelatedDoc) (string, error)
}

// SystemDB is the fan-out path of the GiroCode backfill (ids only, §9.1).
type SystemDB interface {
	AsSystem(ctx context.Context, reason string, fn func(pgx.Tx) error) error
}

// PaperDeps are the ports of the paper work.
type PaperDeps struct {
	Sealer  Sealer
	Tasks   Tasks
	Senders []SenderSource
	// System and Jobs drive the periodic GiroCode backfill; both optional.
	System SystemDB
	Jobs   jobs.ManyInserter
}

// paperKit is shared by the service and the workers; UsePaper fills it before River starts.
type paperKit struct {
	sealer  Sealer
	tasks   Tasks
	senders []SenderSource
	system  SystemDB
	many    jobs.ManyInserter
}

// UsePaper binds the ports of §9.49-§9.51. Call it during wiring, before the job client starts.
func (m *Module) UsePaper(d PaperDeps) {
	*m.paper = paperKit{sealer: d.Sealer, tasks: d.Tasks, senders: d.Senders, system: d.System, many: d.Jobs}
}

// createTask makes a to-do in the owner's scope; without a tasks port it does nothing.
func (k *paperKit) createTask(ctx context.Context, sc scope.Scope, t tasksport.NewTask) error {
	if k == nil || k.tasks == nil {
		return nil
	}
	_, _, err := k.tasks.CreateTask(ctx, sc, t)
	return err
}

func (k *paperKit) closeTask(ctx context.Context, sc scope.Scope, key string) error {
	if k == nil || k.tasks == nil {
		return nil
	}
	_, err := k.tasks.CloseTask(ctx, sc, key)
	return err
}
