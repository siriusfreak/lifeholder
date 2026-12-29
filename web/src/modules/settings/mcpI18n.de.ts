import type { LocaleMessages } from '../../i18n/messages.ts'
import type { mcpMessages } from './mcpI18n.ts'

// German of mcpMessages (mcpI18n.ts), loaded when German is first used.
export default {
  'mcp.title': 'Claude und andere MCP-Clients',
  'mcp.intro':
    'Ein persönliches Token lässt Claude Code oder Claude Desktop Ihre Daten lesen: es sieht genau, was Sie in der App sehen. Änderungen werden nur vorgeschlagen — Sie genehmigen sie auf der Startseite unter «Zu entscheiden». Post nur, wenn Sie es erlauben. Ihr Partner sieht Ihre Tokens nie.',
  'mcp.empty': 'Noch keine Tokens.',
  'mcp.name': 'Name',
  'mcp.namePlaceholder': 'Claude Code auf dem Laptop',
  'mcp.allowMail': 'Suche in meiner Post erlauben',
  'mcp.allowMailHint':
    'Ohne das kann das Token die E-Mails selbst nicht lesen und keine Regeln auf Post bauen. Bereits daraus gewonnene Daten (Belege, Bestellungen, Pakete, Abos) bleiben sichtbar, wie in der App.',
  'mcp.create': 'Token erstellen',
  'mcp.new': 'Neues Token',
  'mcp.newTitle': 'Neues Token',
  'mcp.kind': 'MCP-Verbindung',
  'mcp.toolsWrite': 'Der Änderungszugriff fügt hinzu: {list}',
  'mcp.hint': '…{hint}',
  'mcp.chipMail': 'Post',
  'mcp.chipRevoked': 'widerrufen',
  'mcp.created': 'erstellt {when}',
  'mcp.used': 'benutzt {when}',
  'mcp.neverUsed': 'nie benutzt',
  'mcp.revoke': 'Widerrufen',
  'mcp.revokeConfirm': '„{name}“ widerrufen? Der Client verliert sofort den Zugriff.',
  'mcp.revokeYes': 'Ja, widerrufen',
  'mcp.secretTitle': 'Token „{name}“ erstellt',
  'mcp.secretOnce':
    'Kopieren Sie es jetzt: es wird nur einmal gezeigt, gespeichert wird nur ein Fingerabdruck.',
  'mcp.copy': 'Kopieren',
  'mcp.copied': 'Kopiert',
  'mcp.claudeCode': 'Claude Code — im Terminal ausführen:',
  'mcp.jsonConfig':
    'Oder zu .mcp.json (Claude Code) / den MCP-Einstellungen Ihres Clients hinzufügen:',
  'mcp.done': 'Fertig, ich habe es gespeichert',
  'mcp.tools': 'Werkzeuge ({count})',
  'mcp.toolsMail': 'Der Postzugriff fügt hinzu: {list}',
  'mcp.network':
    '{url} ist überall erreichbar, wo die App selbst es ist: in einem privaten Netz, von dort oder über dessen VPN.',
  'mcp.tokens.allowWrite': 'Änderungen erlauben (lesen und schreiben)',
  'mcp.tokens.allowWriteHint':
    'Der Client darf Daten dann selbst korrigieren (Kategorien, Belege, Verknüpfungen, Abos, Steuerhinweise, Aufgaben) und Hintergrundaufträge neu starten — er zeigt jede Änderung zuerst als Plan und wendet sie dann an, und alles lässt sich zurücksetzen. Post lässt sich nie ändern. Nur für einen Client, dem Sie vertrauen, und lassen Sie ihn nachfragen, bevor er Änderungen anwendet.',
  'mcp.tokens.readWriteBadge': 'lesen und schreiben',
  'mcp.tokens.changesBadge': 'kann Daten ändern',
  'mcp.tokens.partialWrite':
    'Das Token kann bereits Daten ändern (Rechte unten), aber nicht mit jedem Schreibrecht: der Schalter gewährt den Rest. Rechte entziehen Sie unter «Bearbeiten».',
  'error.mcp_too_many_tokens':
    'zu viele aktive Tokens — widerrufen Sie zuerst eines, das Sie nicht mehr nutzen',
  'mcp.oauth.title': 'Mit OAuth anmelden (Claude Code) — kein Token',
  'mcp.oauth.intro':
    'Claude Code kann sich wie die App mit Ihrem Keycloak-Konto anmelden: es gibt kein Token zu kopieren. Im Terminal ausführen:',
  'mcp.oauth.then':
    'Dann in Claude Code: /mcp → lifeholder → Authenticate und im Browser anmelden. Nach der ersten Anmeldung erscheint der Client hier, nur lesend; Änderungen und Post erlauben Sie. Melden Sie sich vorher mindestens einmal in der App selbst an.',
  'mcp.oauth.name': 'Claude Code (OAuth)',
  'mcp.oauth.chip': 'OAuth',
  'mcp.oauth.since': 'angemeldet seit {when}, Client {client}',
  'mcp.oauth.block': 'Sperren',
  'mcp.oauth.blockConfirm':
    'Diesen Client für Sie sperren? Er verliert sofort den Zugriff, bis Sie ihn wieder aktivieren.',
  'mcp.oauth.blockYes': 'Ja, sperren',
  'mcp.oauth.blocked': 'gesperrt',
  'mcp.oauth.enable': 'Wieder aktivieren',
  'mcp.edit': 'Bearbeiten',
  'mcp.mode.interactive': 'interaktiv',
  'mcp.mode.autonomous': 'autonom',
  'mcp.mode.interactiveTitle': 'Interaktiv',
  'mcp.mode.autonomousTitle': 'Autonom',
  'mcp.access.title': 'Rechte: {name}',
  'mcp.access.save': 'Speichern',
  'mcp.access.mode': 'Modus',
  'mcp.access.rights': 'Rechte',
  'mcp.access.interactiveHint':
    'Sie sitzen im Client: eine Änderung, die die Richtlinie dem Agenten erlaubt, wird nach Ihrem «Ja» im Gespräch angewendet. Alles andere ist eine Karte unter «Zu entscheiden».',
  'mcp.access.autonomousHint':
    'Der Client arbeitet ohne Sie (Claude Code auf einem Server, cron): er bereitet nur Pläne vor; Sie wenden sie in der App über den Link des Plans an.',
  'mcp.access.mailFixed':
    'Der Postzugriff eines persönlichen Tokens wird beim Erstellen gewählt; ein eigenes Token für die Post ist besser.',
  'mcp.access.mailOn':
    'Das Token liest Ihre Post (beim Erstellen gewählt): was es in geteilte Einträge schreibt, wartet auf Ihre Genehmigung.',
  'mcp.mask.title': 'In Antworten maskieren',
  'mcp.mask.hint':
    'Ein MCP-Client ist ein Dienst außerhalb des Haushalts. Was Sie anhaken, ersetzt der Server in jeder Antwort durch eine Markierung ([IBAN_DE_1], ‹Betrag›); Pläne nennen Einträge per ID, sie funktionieren also weiter. Beträge werden in Betragsfeldern verborgen; ein in Text geschriebener Betrag (eine Beschreibung, eine Notiz, ein Brief) kann bleiben. Eine maskierte Zahl kommt als Markierungstext, nicht als Zahl: ein Client, der diese Felder summiert, kann sie nicht addieren.',
  'mcp.mask.list': 'Maskierung: {list}',
  'mcp.mask.none': 'keine Maskierung',
  'mcp.mask.iban': 'IBAN',
  'mcp.mask.card': 'Kartennummern',
  'mcp.mask.social_security': 'Sozialversicherungsnummer',
  'mcp.mask.tax_id': 'Steuer-ID',
  'mcp.mask.id_document': 'Ausweisnummern',
  'mcp.mask.phone': 'Telefonnummern',
  'mcp.mask.amount': 'Beträge',
  'mcp.mask.member_name': 'Name des Partners',
  'mcp.mask.document_text': 'Scantext',
  'mcp.scope.read': 'Einträge lesen',
  'mcp.scope.plan': 'Pläne vorbereiten',
  'mcp.scope.apply': 'Nach der Richtlinie anwenden',
  'mcp.scope.jobs': 'Aufträge neu starten',
  'mcp.scope.mail': 'Meine Post lesen',
  'mcp.lastCall': 'letzter Aufruf: {tool}, {when} · {n} insgesamt',
  'mcp.allCalls': 'Protokoll',
} satisfies LocaleMessages<typeof mcpMessages>
