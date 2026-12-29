import type { LocaleMessages } from '../../i18n/messages.ts'
import type { jobLabels } from './labels.ts'

// German of jobLabels (labels.ts), loaded when German is first used.
export default {
  'area.actions': 'Aktionen',
  'area.events': 'Ereignisse',
  'area.search': 'Suche',
  'area.tax': 'Steuern',
  'job.generic': '{area}: Hintergrundjob',
  'job.search.embed': 'Suche: einen Eintrag indexieren',
  'job.search.embed_sweep': 'Suche: Fehlendes indexieren',
  'job.search.index': 'Suche: Index',
  'job.tax.evaluate': 'Steuern: ein Jahr neu berechnen',
  'job.tax.purchases_classify': 'Steuern: Käufe prüfen',
  'job.tax.purchases_refresh': 'Steuern: Käufe aktualisieren',
  'job.tax.trips_refresh': 'Steuern: Reisen aktualisieren',
  'err.cancelled': 'Der Job wurde abgebrochen und wird nicht wiederholt',
  'err.timeout': 'hat zu lange gedauert',
  'err.rateLimit': 'Der Dienst hat die Zahl der Anfragen begrenzt',
  'err.auth': 'kein Zugriff: Die Quelle muss neu verbunden werden',
  'err.network': 'Der Dienst war nicht erreichbar',
  'err.upstream': 'Der Dienst hat einen Fehler gemeldet',
  'err.carrier': 'Der Zusteller hat keinen Paketstatus geliefert',
  'err.account': 'Das Konto ist nicht verknüpft, oder die Bank hat den Zugang geschlossen',
  'err.calendarSetup': 'Der Kalender ist nicht eingerichtet',
  'err.extract': 'Das Dokument konnte nicht gelesen werden',
  'err.other': 'Der Job ist fehlgeschlagen',
  'err.details': 'Details',
} satisfies LocaleMessages<typeof jobLabels>
