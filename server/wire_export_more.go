package server

import (
	"context"
	"fmt"
	"slices"

	"github.com/siriusfreak/lifeholder/internal/comments"
	"github.com/siriusfreak/lifeholder/internal/export"
	"github.com/siriusfreak/lifeholder/internal/llmlog"
	"github.com/siriusfreak/lifeholder/sdk/llm"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// ---- comments (§9.63): the threads the member sees, their comments and «спросить супруга» requests.
// A comment belongs to its author, a request to the member who asked; a household thread's rows are
// shared, so the spouse's replies go in only when household data is ticked. ----

type exportComments struct{ svc *comments.Service }

func (exportComments) Name() string { return "comments" }

var commentCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("thread_id", export.TypeID, "ID обсуждения", "Thread ID", "Diskussions-ID"),
	col("subject_kind", export.TypeText, "О чём", "About", "Betrifft"),
	col("subject_id", export.TypeID, "ID записи", "Record ID", "Datensatz-ID"),
	col("body", export.TypeText, "Текст", "Text", "Text"),
	col("created_at", export.TypeDateTime, "Написано", "Written", "Geschrieben"),
	col("edited_at", export.TypeDateTime, "Изменено", "Edited", "Bearbeitet"),
	col("thread_resolved_at", export.TypeDateTime, "Обсуждение закрыто", "Thread resolved", "Diskussion erledigt"),
}

var commentRequestCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("thread_id", export.TypeID, "ID обсуждения", "Thread ID", "Diskussions-ID"),
	col("subject_kind", export.TypeText, "О чём", "About", "Betrifft"),
	col("subject_id", export.TypeID, "ID записи", "Record ID", "Datensatz-ID"),
	col("kind", export.TypeText, "Вид", "Kind", "Art"),
	col("assigned_to_me", export.TypeBool, "Спросили меня", "Asked me", "An mich"),
	col("status", export.TypeText, "Статус", "Status", "Status"),
	col("created_at", export.TypeDateTime, "Создан", "Created", "Angelegt"),
	col("closed_at", export.TypeDateTime, "Закрыт", "Closed", "Geschlossen"),
}

func (a exportComments) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	var threads []comments.ExportThread
	if err := a.svc.Each(ctx, sc, func(t comments.ExportThread) error {
		threads = append(threads, t)
		return nil
	}); err != nil {
		return err
	}
	rows, err := out.Table(export.TableSpec{Name: "comments/comments", Columns: commentCols,
		Title: export.L{RU: "Комментарии", EN: "Comments", DE: "Kommentare"}})
	if err != nil {
		return err
	}
	for _, t := range threads {
		for _, c := range t.Comments {
			if err := rows.Add(export.Row{OwnerID: c.AuthorID, Shared: shared(t.Thread.Visibility), Values: []any{c.ID,
				t.Thread.ID, t.Thread.SubjectKind, t.Thread.SubjectID, c.Body, c.CreatedAt, c.EditedAt, t.Thread.ResolvedAt}}); err != nil {
				return err
			}
		}
	}
	rows, err = out.Table(export.TableSpec{Name: "comments/requests", Columns: commentRequestCols,
		Title: export.L{RU: "Вопросы супругу и проверки", EN: "Questions and review requests", DE: "Rückfragen und Prüfbitten"}})
	if err != nil {
		return err
	}
	for _, t := range threads {
		for _, r := range t.Requests {
			if err := rows.Add(export.Row{OwnerID: r.AskerID, Shared: true, Values: []any{r.ID, t.Thread.ID, t.Thread.SubjectKind,
				t.Thread.SubjectID, r.Kind, r.AssigneeID == sc.UserID, r.Status, r.CreatedAt, r.ClosedAt}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- LLM call log (§9.62): the member's own «which model saw what» rows (private by CHECK; never
// prompt or answer text, so the archive holds none either). ----

type exportLLMLog struct{ svc *llmlog.Service }

func (exportLLMLog) Name() string { return "llmlog" }

var llmCallCols = []export.Column{
	col("id", export.TypeID, "ID", "ID", "ID"),
	col("task", export.TypeText, "Задача", "Task", "Aufgabe"),
	col("provider", export.TypeText, "Провайдер", "Provider", "Anbieter"),
	col("model", export.TypeText, "Модель", "Model", "Modell"),
	col("started_at", export.TypeDateTime, "Начало", "Started", "Beginn"),
	col("duration_ms", export.TypeInt, "Длительность, мс", "Duration, ms", "Dauer, ms"),
	col("outcome", export.TypeText, "Итог", "Outcome", "Ergebnis"),
	col("input_tokens", export.TypeInt, "Токены на входе", "Input tokens", "Eingabe-Token"),
	col("output_tokens", export.TypeInt, "Токены на выходе", "Output tokens", "Ausgabe-Token"),
	col("cache_read_tokens", export.TypeInt, "Токены из кэша", "Cache read tokens", "Cache-Lese-Token"),
	col("cache_write_tokens", export.TypeInt, "Токены в кэш", "Cache write tokens", "Cache-Schreib-Token"),
	col("masked", export.TypeList, "Скрыто (класс:число)", "Masked (class:count)", "Maskiert (Klasse:Anzahl)"),
	col("kept", export.TypeList, "Отправлено как есть (класс:число:причина)", "Sent as is (class:count:reason)",
		"Unmaskiert (Klasse:Anzahl:Grund)"),
	col("attachments", export.TypeInt, "Файлы без маскировки", "Unmasked files", "Unmaskierte Dateien"),
}

const llmExportPage = 200

func (a exportLLMLog) Export(ctx context.Context, sc scope.Scope, q export.Query, out export.Sink) error {
	if q.TaxOnly() {
		return nil
	}
	rows, err := out.Table(export.TableSpec{Name: "llmlog/calls", Columns: llmCallCols,
		Title: export.L{RU: "Что видели модели", EN: "Which model saw what", DE: "Was die Modelle gesehen haben"}})
	if err != nil {
		return err
	}
	cursor := ""
	for {
		page, err := a.svc.List(ctx, sc, cursor, llmExportPage, "")
		if err != nil {
			return err
		}
		for _, c := range page.Items {
			if err := rows.Add(export.Row{OwnerID: sc.UserID, Values: []any{c.ID, c.Task, c.Provider, c.Model,
				c.StartedAt, c.DurationMS, c.Outcome, c.Usage.InputTokens, c.Usage.OutputTokens, c.Usage.CacheReadTokens,
				c.Usage.CacheWriteTokens, maskedList(c.Masked), keptList(c.Kept), c.Attachments}}); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		cursor = page.NextCursor
	}
}

func maskedList(m map[llm.Class]int) []string {
	out := make([]string, 0, len(m))
	for c, n := range m {
		out = append(out, fmt.Sprintf("%s:%d", c, n))
	}
	slices.Sort(out)
	return out
}

func keptList(m map[llm.Class]llm.Kept) []string {
	out := make([]string, 0, len(m))
	for c, k := range m {
		out = append(out, fmt.Sprintf("%s:%d:%s", c, k.N, k.Reason))
	}
	slices.Sort(out)
	return out
}
