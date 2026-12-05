//go:build !router

package pages

import "strings"

// Langs are the 11 languages of the pages (the box UI's), in the order of each text row.
var langs = [...]string{"en", "hu", "de", "fr", "uk", "ro", "it", "es", "pt", "pt-br", "zh"}

// langNames are the language menu's entries, each in its own language.
var langNames = [...]string{"English", "Magyar", "Deutsch", "Français", "Українська", "Română", "Italiano",
	"Español", "Português", "Português (Brasil)", "中文"}

// key is one visible text; the pages use keys only, never a text as data.
type key int

const (
	kTitle key = iota
	kSearch
	kPlaceholder
	kBox
	kName
	kCase
	kISP
	kCustomer
	kLastSeen
	kVersion
	kNone
	kBack
	kTests
	kRecent
	kCSV
	kTime
	kEngine
	kDown
	kUp
	kServer
	kStatus
	kAll
	kWithResult
	kWithout
	kFrom
	kUntil
	kFilter
	kChart
	kNoRows
	kLogin
	kNoPassword
	kBusy
	kLocked
	kNotFound
	kLanguage
	kShown
	kAvgDown
	kAvgUp
	kAvgPing
	kContract
	kBelow
	kDays
	kDiag
	kDiagFrom
	kDiagOlder
	kDiagNone
	kDiagOff
	kRemote
	kRemoteHint
	kRemoteOff
	kCmdSpeedtest
	kCmdDiagnostics
	kCmdUpload
	kCommands
	kResult
	kServerID
	kQueued
	kCmdRefused
	kCrossSite
	kState
	kConflicts
	kWaitHint
	kArrived
	kStoredUp
	kOnServer
	kAudit
	kAuditNone
	kChain
	kOpened
	kSource
	kRecords
	kCurrent
	kClosed
	kRotated
	kAuditConflict
	kConflictHint
	kChainHint
	kRefusedN
	kStoredVer
	kOtherVer
	kLogs
	kLevel
	kComponent
	kLogsNone
	numKeys
)

// texts holds every key in the 11 languages (the order of langs). Units, "Ping", "CSV" and
// "ISP" stay as they are.
var texts = [numKeys][len(langs)]string{
	kTitle:       {"Measurement collector", "Mérésgyűjtő", "Messwert-Sammler", "Collecteur de mesures", "Збирач вимірювань", "Colector de măsurători", "Raccoglitore di misure", "Recopilador de mediciones", "Coletor de medições", "Coletor de medições", "测量收集器"},
	kSearch:      {"Search", "Keresés", "Suchen", "Rechercher", "Пошук", "Caută", "Cerca", "Buscar", "Pesquisar", "Pesquisar", "搜索"},
	kPlaceholder: {"Box ID, name, case number, customer number or ISP", "Doboz-ID, név, ügyszám, ügyfélszám vagy szolgáltató", "Box-ID, Name, Fallnummer, Kundennummer oder Anbieter", "ID du boîtier, nom, numéro de dossier, numéro client ou FAI", "ID пристрою, назва, номер справи, номер клієнта або провайдер", "ID cutie, nume, număr de caz, număr de client sau furnizor", "ID box, nome, numero pratica, numero cliente o provider", "ID de la caja, nombre, número de caso, número de cliente o proveedor", "ID da caixa, nome, número do processo, número de cliente ou operador", "ID da caixa, nome, número do chamado, número de cliente ou provedor", "设备 ID、名称、工单号、客户号或运营商"},
	kBox:         {"Box", "Doboz", "Box", "Boîtier", "Пристрій", "Cutie", "Box", "Caja", "Caixa", "Caixa", "设备"},
	kName:        {"Name", "Név", "Name", "Nom", "Назва", "Nume", "Nome", "Nombre", "Nome", "Nome", "名称"},
	kCase:        {"Case", "Ügyszám", "Fall", "Dossier", "Справа", "Caz", "Pratica", "Caso", "Processo", "Chamado", "工单"},
	kISP:         {"ISP", "Szolgáltató", "Anbieter", "FAI", "Провайдер", "Furnizor", "Provider", "Proveedor", "Operador", "Provedor", "运营商"},
	kCustomer:    {"Customer no.", "Ügyfélszám", "Kundennr.", "N° client", "Номер клієнта", "Nr. client", "N. cliente", "N.º de cliente", "N.º de cliente", "Nº do cliente", "客户号"},
	kLastSeen:    {"Last upload", "Utolsó küldés", "Letzter Upload", "Dernier envoi", "Останнє надсилання", "Ultima trimitere", "Ultimo invio", "Último envío", "Último envio", "Último envio", "最近上传"},
	kVersion:     {"Version", "Verzió", "Version", "Version", "Версія", "Versiune", "Versione", "Versión", "Versão", "Versão", "版本"},
	kNone:        {"No box found.", "Nincs találat.", "Keine Box gefunden.", "Aucun boîtier trouvé.", "Пристроїв не знайдено.", "Nicio cutie găsită.", "Nessun box trovato.", "No se encontró ninguna caja.", "Nenhuma caixa encontrada.", "Nenhuma caixa encontrada.", "未找到设备。"},
	kBack:        {"All boxes", "Minden doboz", "Alle Boxen", "Tous les boîtiers", "Усі пристрої", "Toate cutiile", "Tutti i box", "Todas las cajas", "Todas as caixas", "Todas as caixas", "所有设备"},
	kTests:       {"Speed tests", "Sebességmérések", "Geschwindigkeitstests", "Tests de débit", "Тести швидкості", "Teste de viteză", "Test di velocità", "Pruebas de velocidad", "Testes de velocidade", "Testes de velocidade", "测速"},
	kRecent:      {"Latest speed tests", "Legutóbbi sebességmérések", "Neueste Geschwindigkeitstests", "Derniers tests de débit", "Останні тести швидкості", "Cele mai recente teste de viteză", "Ultimi test di velocità", "Últimas pruebas de velocidad", "Últimos testes de velocidade", "Últimos testes de velocidade", "最近的测速"},
	kCSV:         {"Download all speed tests (CSV)", "Az összes sebességmérés letöltése (CSV)", "Alle Geschwindigkeitstests herunterladen (CSV)", "Télécharger tous les tests de débit (CSV)", "Завантажити всі тести швидкості (CSV)", "Descarcă toate testele de viteză (CSV)", "Scarica tutti i test di velocità (CSV)", "Descargar todas las pruebas de velocidad (CSV)", "Transferir todos os testes de velocidade (CSV)", "Baixar todos os testes de velocidade (CSV)", "下载全部测速结果 (CSV)"},
	kTime:        {"Time", "Idő", "Zeit", "Heure", "Час", "Ora", "Ora", "Hora", "Hora", "Horário", "时间"},
	kEngine:      {"Engine", "Motor", "Engine", "Moteur", "Рушій", "Motor", "Motore", "Motor", "Motor", "Mecanismo", "测速引擎"},
	kDown:        {"Download", "Letöltés", "Download", "Téléchargement", "Завантаження", "Descărcare", "Download", "Descarga", "Transferência", "Download", "下载"},
	kUp:          {"Upload", "Feltöltés", "Upload", "Envoi", "Вивантаження", "Încărcare", "Upload", "Subida", "Envio", "Upload", "上传"},
	kServer:      {"Server", "Szerver", "Server", "Serveur", "Сервер", "Server", "Server", "Servidor", "Servidor", "Servidor", "服务器"},
	kStatus:      {"Status", "Állapot", "Status", "État", "Стан", "Stare", "Stato", "Estado", "Estado", "Status", "状态"},
	kAll:         {"All", "Mind", "Alle", "Tous", "Усі", "Toate", "Tutti", "Todas", "Todos", "Todos", "全部"},
	kWithResult:  {"With result", "Eredménnyel", "Mit Ergebnis", "Avec résultat", "З результатом", "Cu rezultat", "Con risultato", "Con resultado", "Com resultado", "Com resultado", "有结果"},
	kWithout:     {"Without result", "Eredmény nélkül", "Ohne Ergebnis", "Sans résultat", "Без результату", "Fără rezultat", "Senza risultato", "Sin resultado", "Sem resultado", "Sem resultado", "无结果"},
	kFrom:        {"From", "Ettől", "Von", "Du", "Від", "De la", "Dal", "Desde", "De", "De", "从"},
	kUntil:       {"Until", "Eddig", "Bis", "Au", "До", "Până la", "Al", "Hasta", "Até", "Até", "到"},
	kFilter:      {"Filter", "Szűrés", "Filtern", "Filtrer", "Фільтрувати", "Filtrează", "Filtra", "Filtrar", "Filtrar", "Filtrar", "筛选"},
	kChart:       {"Download and upload (Mbit/s)", "Letöltés és feltöltés (Mbit/s)", "Download und Upload (Mbit/s)", "Téléchargement et envoi (Mbit/s)", "Завантаження і вивантаження (Мбіт/с)", "Descărcare și încărcare (Mbit/s)", "Download e upload (Mbit/s)", "Descarga y subida (Mbit/s)", "Transferência e envio (Mbit/s)", "Download e upload (Mbit/s)", "下载和上传 (Mbit/s)"},
	kNoRows:      {"No speed test matches.", "Nincs megfelelő sebességmérés.", "Kein Geschwindigkeitstest passt.", "Aucun test de débit ne correspond.", "Немає відповідних тестів швидкості.", "Niciun test de viteză nu corespunde.", "Nessun test di velocità corrisponde.", "Ninguna prueba de velocidad coincide.", "Nenhum teste de velocidade corresponde.", "Nenhum teste de velocidade corresponde.", "没有匹配的测速。"},
	kLogin:       {"Login required.", "Bejelentkezés szükséges.", "Anmeldung erforderlich.", "Connexion requise.", "Потрібен вхід.", "Autentificare necesară.", "Accesso richiesto.", "Se requiere iniciar sesión.", "É necessário iniciar sessão.", "É necessário fazer login.", "需要登录。"},
	kNoPassword:  {"No admin password is set. Run: nmb-collector set-password", "Nincs admin jelszó beállítva. Futtasd: nmb-collector set-password", "Kein Admin-Passwort gesetzt. Ausführen: nmb-collector set-password", "Aucun mot de passe admin défini. Lancez : nmb-collector set-password", "Пароль адміністратора не задано. Виконайте: nmb-collector set-password", "Nu este setată nicio parolă de administrator. Rulați: nmb-collector set-password", "Nessuna password admin impostata. Esegui: nmb-collector set-password", "No hay contraseña de administrador. Ejecute: nmb-collector set-password", "Não há palavra-passe de administrador. Execute: nmb-collector set-password", "Nenhuma senha de administrador definida. Execute: nmb-collector set-password", "未设置管理员密码。请运行：nmb-collector set-password"},
	kBusy:        {"Busy, try again shortly.", "Foglalt, próbáld újra kicsit később.", "Ausgelastet, bitte gleich erneut versuchen.", "Occupé, réessayez dans un instant.", "Зайнято, спробуйте трохи згодом.", "Ocupat, încercați din nou în curând.", "Occupato, riprova tra poco.", "Ocupado, inténtelo de nuevo en breve.", "Ocupado, tente novamente daqui a pouco.", "Ocupado, tente novamente em instantes.", "繁忙，请稍后重试。"},
	kLocked:      {"Too many failed logins. Try again later.", "Túl sok sikertelen bejelentkezés. Próbáld újra később.", "Zu viele fehlgeschlagene Anmeldungen. Später erneut versuchen.", "Trop de connexions échouées. Réessayez plus tard.", "Забагато невдалих спроб входу. Спробуйте пізніше.", "Prea multe autentificări eșuate. Încercați mai târziu.", "Troppi accessi non riusciti. Riprova più tardi.", "Demasiados inicios de sesión fallidos. Inténtelo más tarde.", "Demasiadas tentativas de início de sessão falhadas. Tente mais tarde.", "Muitas tentativas de login falharam. Tente mais tarde.", "登录失败次数过多，请稍后再试。"},
	kNotFound:    {"Not found.", "Nem található.", "Nicht gefunden.", "Introuvable.", "Не знайдено.", "Nu a fost găsit.", "Non trovato.", "No encontrado.", "Não encontrado.", "Não encontrado.", "未找到。"},
	kLanguage:    {"Language", "Nyelv", "Sprache", "Langue", "Мова", "Limbă", "Lingua", "Idioma", "Idioma", "Idioma", "语言"},
	kShown:       {"{n} shown, newest first", "{n} látható, a legújabb elöl", "{n} angezeigt, neueste zuerst", "{n} affichés, les plus récents d'abord", "Показано {n}, найновіші першими", "{n} afișate, cele mai noi primele", "{n} mostrati, i più recenti per primi", "{n} mostradas, las más recientes primero", "{n} mostrados, os mais recentes primeiro", "{n} exibidos, os mais recentes primeiro", "显示 {n} 条，最新的在前"},
	kAvgDown:     {"Average download", "Átlagos letöltés", "Durchschnittlicher Download", "Téléchargement moyen", "Середнє завантаження", "Descărcare medie", "Download medio", "Descarga media", "Transferência média", "Download médio", "平均下载"},
	kAvgUp:       {"Average upload", "Átlagos feltöltés", "Durchschnittlicher Upload", "Envoi moyen", "Середнє вивантаження", "Încărcare medie", "Upload medio", "Subida media", "Envio médio", "Upload médio", "平均上传"},
	kAvgPing:     {"Average ping", "Átlagos ping", "Durchschnittlicher Ping", "Ping moyen", "Середній пінг", "Ping mediu", "Ping medio", "Ping medio", "Ping médio", "Ping médio", "平均延迟"},
	kContract:    {"Subscribed", "Előfizetett", "Vertraglich", "Abonnement", "За договором", "Contractat", "Contratto", "Contratado", "Contratado", "Contratado", "签约速率"},
	kBelow:       {"Below 80% of the subscribed download", "Az előfizetett letöltés 80%-a alatt", "Unter 80 % des vertraglichen Downloads", "Sous 80 % du téléchargement souscrit", "Нижче 80% завантаження за договором", "Sub 80% din descărcarea contractată", "Sotto l'80% del download in contratto", "Por debajo del 80 % de la descarga contratada", "Abaixo de 80% da transferência contratada", "Abaixo de 80% do download contratado", "低于签约下载速率的 80%"},
	kDays:        {"Last {days} days", "Utolsó {days} nap", "Letzte {days} Tage", "{days} derniers jours", "Останні {days} днів", "Ultimele {days} zile", "Ultimi {days} giorni", "Últimos {days} días", "Últimos {days} dias", "Últimos {days} dias", "最近 {days} 天"},
	kDiag:        {"Network diagnostics", "Hálózati diagnosztika", "Netzwerkdiagnose", "Diagnostic réseau", "Діагностика мережі", "Diagnosticare rețea", "Diagnostica di rete", "Diagnóstico de red", "Diagnóstico de rede", "Diagnóstico de rede", "网络诊断"},
	kConflicts:   {"{n} rows arrived under ids that were taken; they wait beside the stored rows (row-swap, upload-remove on the server).", "{n} sor már foglalt azonosítóval érkezett; a tárolt sorok mellett várnak (row-swap, upload-remove a szerveren).", "{n} Zeilen kamen unter bereits vergebenen IDs; sie warten neben den gespeicherten Zeilen (row-swap, upload-remove auf dem Server).", "{n} lignes sont arrivées sous des identifiants déjà pris ; elles attendent à côté des lignes enregistrées (row-swap, upload-remove sur le serveur).", "{n} рядків надійшло під уже зайнятими ідентифікаторами; вони чекають поряд зі збереженими (row-swap, upload-remove на сервері).", "{n} rânduri au sosit sub ID-uri deja folosite; așteaptă lângă rândurile stocate (row-swap, upload-remove pe server).", "{n} righe sono arrivate con ID già usati; attendono accanto alle righe salvate (row-swap, upload-remove sul server).", "{n} filas llegaron con ID ya usados; esperan junto a las filas guardadas (row-swap, upload-remove en el servidor).", "{n} linhas chegaram com ID já usados; aguardam junto às linhas guardadas (row-swap, upload-remove no servidor).", "{n} linhas chegaram com IDs já usados; aguardam ao lado das linhas salvas (row-swap, upload-remove no servidor).", "{n} 行以已被占用的 ID 到达；它们在已存储的行旁等待（服务器上的 row-swap、upload-remove）。"},
	kWaitHint: {"Each waiting row beside the stored row of its id. row-swap exchanges a speed row or event with the stored one; upload-remove of the stored row's upload puts the waiting row in place (a ping hour too). Run upload-remove with --dry-run first.",
		"Minden várakozó sor az azonos azonosítójú tárolt sor mellett. A row-swap felcseréli a sebességmérés- vagy eseménysort a tárolttal; a tárolt sor feltöltésének upload-remove parancsa a várakozó sort teszi a helyére (ping-órát is). Az upload-remove-ot először --dry-run kapcsolóval futtassa.",
		"Jede wartende Zeile neben der gespeicherten Zeile ihrer ID. row-swap tauscht eine Speedtest- oder Ereigniszeile mit der gespeicherten; upload-remove des Uploads der gespeicherten Zeile setzt die wartende Zeile an ihre Stelle (auch eine Ping-Stunde). upload-remove zuerst mit --dry-run ausführen.",
		"Chaque ligne en attente à côté de la ligne enregistrée de son identifiant. row-swap échange une ligne de test de débit ou d'événement avec celle enregistrée ; upload-remove de l'envoi de la ligne enregistrée met la ligne en attente à sa place (une heure de ping aussi). Lancez d'abord upload-remove avec --dry-run.",
		"Кожен рядок, що чекає, поряд зі збереженим рядком його ідентифікатора. row-swap міняє рядок тесту швидкості чи події зі збереженим; upload-remove завантаження збереженого рядка ставить рядок, що чекає, на його місце (і годину пінгу). Спершу запустіть upload-remove з --dry-run.",
		"Fiecare rând în așteptare lângă rândul stocat cu același ID. row-swap schimbă un rând de test de viteză sau de eveniment cu cel stocat; upload-remove pentru încărcarea rândului stocat pune rândul în așteptare în locul lui (și o oră de ping). Rulați întâi upload-remove cu --dry-run.",
		"Ogni riga in attesa accanto alla riga salvata con lo stesso ID. row-swap scambia una riga di test di velocità o di evento con quella salvata; upload-remove del caricamento della riga salvata mette al suo posto la riga in attesa (anche un'ora di ping). Eseguire prima upload-remove con --dry-run.",
		"Cada fila en espera junto a la fila guardada de su ID. row-swap intercambia una fila de prueba de velocidad o de evento con la guardada; upload-remove de la subida de la fila guardada pone la fila en espera en su lugar (también una hora de ping). Ejecute primero upload-remove con --dry-run.",
		"Cada linha em espera ao lado da linha guardada do seu ID. row-swap troca uma linha de teste de velocidade ou de evento com a guardada; upload-remove do envio da linha guardada coloca a linha em espera no seu lugar (também uma hora de ping). Execute primeiro upload-remove com --dry-run.",
		"Cada linha em espera ao lado da linha salva do seu ID. row-swap troca uma linha de teste de velocidade ou de evento com a salva; upload-remove do envio da linha salva coloca a linha em espera no lugar dela (também uma hora de ping). Rode primeiro upload-remove com --dry-run.",
		"每个等待的行都列在其 ID 的已存储行旁。row-swap 将测速行或事件行与已存储的行互换；对已存储行所属上传执行 upload-remove 会让等待的行就位（ping 小时同样适用）。请先用 --dry-run 运行 upload-remove。"},
	kArrived:        {"Arrived with upload", "Feltöltés, amellyel érkezett", "Gekommen mit Upload", "Arrivée avec l'envoi", "Надійшов із завантаженням", "Sosit cu încărcarea", "Arrivata con il caricamento", "Llegó con la subida", "Chegou com o envio", "Chegou com o envio", "随上传到达"},
	kStoredUp:       {"Stored row from upload", "Tárolt sor feltöltése", "Gespeicherte Zeile aus Upload", "Ligne enregistrée de l'envoi", "Збережений рядок із завантаження", "Rând stocat din încărcarea", "Riga salvata dal caricamento", "Fila guardada de la subida", "Linha guardada do envio", "Linha salva do envio", "已存储行所属上传"},
	kOnServer:       {"Command on the server", "Parancs a szerveren", "Befehl auf dem Server", "Commande sur le serveur", "Команда на сервері", "Comandă pe server", "Comando sul server", "Orden en el servidor", "Comando no servidor", "Comando no servidor", "服务器上的命令"},
	kAudit:          {"Maintenance audit", "Karbantartási napló", "Wartungsprotokoll", "Journal d'audit de maintenance", "Журнал аудиту обслуговування", "Jurnal de audit al mentenanței", "Registro di audit della manutenzione", "Registro de auditoría de mantenimiento", "Registo de auditoria da manutenção", "Registro de auditoria da manutenção", "维护审计记录"},
	kAuditNone:      {"No audit records from this box.", "Ettől a doboztól nincs auditbejegyzés.", "Keine Audit-Einträge von dieser Box.", "Aucun enregistrement d'audit de ce boîtier.", "Від цього пристрою немає записів аудиту.", "Nicio înregistrare de audit de la această cutie.", "Nessun record di audit da questo box.", "No hay registros de auditoría de esta caja.", "Sem registos de auditoria desta caixa.", "Nenhum registro de auditoria desta caixa.", "此设备没有审计记录。"},
	kChain:          {"Chain", "Lánc", "Kette", "Chaîne", "Ланцюжок", "Lanț", "Catena", "Cadena", "Cadeia", "Cadeia", "链"},
	kOpened:         {"Opened", "Megnyitva", "Eröffnet", "Ouverte", "Відкрито", "Deschis", "Aperta", "Abierta", "Aberta", "Aberta", "开启时间"},
	kSource:         {"Source address", "Forráscím", "Quelladresse", "Adresse source", "Адреса джерела", "Adresă sursă", "Indirizzo di origine", "Dirección de origen", "Endereço de origem", "Endereço de origem", "来源地址"},
	kRecords:        {"Records", "Bejegyzések", "Einträge", "Enregistrements", "Записи", "Înregistrări", "Record", "Registros", "Registos", "Registros", "记录"},
	kCurrent:        {"current", "aktuális", "aktuell", "en cours", "поточний", "curent", "attuale", "actual", "atual", "atual", "当前"},
	kClosed:         {"closed", "lezárt", "geschlossen", "fermée", "закритий", "închis", "chiusa", "cerrada", "fechada", "fechada", "已关闭"},
	kRotated:        {"closed by audit-rotate", "audit-rotate zárta le", "durch audit-rotate geschlossen", "fermée par audit-rotate", "закрито через audit-rotate", "închis prin audit-rotate", "chiusa da audit-rotate", "cerrada por audit-rotate", "fechada por audit-rotate", "fechada por audit-rotate", "已由 audit-rotate 关闭"},
	kAuditConflict:  {"audit conflict", "auditütközés", "Audit-Konflikt", "conflit d'audit", "конфлікт аудиту", "conflict de audit", "conflitto di audit", "conflicto de auditoría", "conflito de auditoria", "conflito de auditoria", "审计冲突"},
	kConflictHint:   {"Records arrived that differ from the stored ones or do not link to them. Both versions are kept. Maintenance mode on this box stays refused until you have looked and run audit-rotate on the server.", "Olyan bejegyzések érkeztek, amelyek eltérnek a tároltaktól vagy nem kapcsolódnak hozzájuk. Mindkét változat megmarad. A doboz karbantartási módja tiltva marad, amíg át nem nézte és le nem futtatta a szerveren az audit-rotate parancsot.", "Es kamen Einträge, die von den gespeicherten abweichen oder nicht an sie anschließen. Beide Fassungen bleiben erhalten. Der Wartungsmodus dieser Box bleibt gesperrt, bis Sie sie geprüft und auf dem Server audit-rotate ausgeführt haben.", "Des enregistrements sont arrivés qui diffèrent de ceux stockés ou ne s'y enchaînent pas. Les deux versions sont conservées. Le mode maintenance de ce boîtier reste refusé tant que vous n'avez pas vérifié et lancé audit-rotate sur le serveur.", "Надійшли записи, що відрізняються від збережених або не пов'язані з ними. Обидві версії збережено. Режим обслуговування цього пристрою лишається забороненим, доки ви не перевірите їх і не виконаєте audit-rotate на сервері.", "Au sosit înregistrări care diferă de cele stocate sau nu se leagă de ele. Ambele versiuni sunt păstrate. Modul de mentenanță al acestei cutii rămâne refuzat până când verificați și rulați audit-rotate pe server.", "Sono arrivati record diversi da quelli memorizzati o non collegati a essi. Entrambe le versioni sono conservate. La modalità manutenzione di questo box resta rifiutata finché non li hai controllati ed eseguito audit-rotate sul server.", "Llegaron registros que difieren de los guardados o no se enlazan con ellos. Se conservan ambas versiones. El modo de mantenimiento de esta caja sigue rechazado hasta que los revise y ejecute audit-rotate en el servidor.", "Chegaram registos diferentes dos guardados ou que não se ligam a eles. Ambas as versões são mantidas. O modo de manutenção desta caixa continua recusado até os verificar e executar audit-rotate no servidor.", "Chegaram registros diferentes dos armazenados ou que não se ligam a eles. As duas versões são mantidas. O modo de manutenção desta caixa continua recusado até você verificar e executar audit-rotate no servidor.", "收到的记录与已存储的不同或无法与之衔接。两个版本都已保留。在您检查并在服务器上运行 audit-rotate 之前，此设备的维护模式将一直被拒绝。"},
	kChainHint:      {"Every chain is listed: anyone holding this box's key can open one.", "Minden lánc látható: bárki megnyithat egyet, akinél ennek a doboznak a kulcsa van.", "Jede Kette wird gezeigt: Wer den Schlüssel dieser Box hat, kann eine eröffnen.", "Chaque chaîne est listée : quiconque détient la clé de ce boîtier peut en ouvrir une.", "Показано кожен ланцюжок: будь-хто з ключем цього пристрою може відкрити новий.", "Fiecare lanț este afișat: oricine deține cheia acestei cutii poate deschide unul.", "Ogni catena è elencata: chiunque abbia la chiave di questo box può aprirne una.", "Se muestra cada cadena: cualquiera con la clave de esta caja puede abrir una.", "Cada cadeia é listada: quem tiver a chave desta caixa pode abrir uma.", "Cada cadeia é listada: qualquer pessoa com a chave desta caixa pode abrir uma.", "列出每条链：持有此设备密钥的任何人都可以开启一条。"},
	kRefusedN:       {"{n} records refused past the cap", "{n} bejegyzés elutasítva a korlát felett", "{n} Einträge über der Grenze abgewiesen", "{n} enregistrements refusés au-delà de la limite", "{n} записів відхилено понад ліміт", "{n} înregistrări refuzate peste limită", "{n} record rifiutati oltre il limite", "{n} registros rechazados por encima del límite", "{n} registos recusados acima do limite", "{n} registros recusados acima do limite", "超出上限被拒绝的记录：{n}"},
	kStoredVer:      {"Stored version", "Tárolt változat", "Gespeicherte Fassung", "Version stockée", "Збережена версія", "Versiunea stocată", "Versione memorizzata", "Versión guardada", "Versão guardada", "Versão armazenada", "已存储版本"},
	kOtherVer:       {"Conflicting upload", "Ütköző feltöltés", "Abweichender Upload", "Envoi en conflit", "Конфліктне надсилання", "Încărcare în conflict", "Caricamento in conflitto", "Envío en conflicto", "Envio em conflito", "Envio em conflito", "冲突的上传"},
	kLogs:           {"Log lines", "Naplósorok", "Protokollzeilen", "Lignes de journal", "Рядки журналу", "Linii de jurnal", "Righe di log", "Líneas de registro", "Linhas de registo", "Linhas de log", "日志行"},
	kLevel:          {"Level", "Szint", "Stufe", "Niveau", "Рівень", "Nivel", "Livello", "Nivel", "Nível", "Nível", "级别"},
	kComponent:      {"Component", "Összetevő", "Komponente", "Composant", "Компонент", "Componentă", "Componente", "Componente", "Componente", "Componente", "组件"},
	kLogsNone:       {"No log lines stored.", "Nincs tárolt naplósor.", "Keine Protokollzeilen gespeichert.", "Aucune ligne de journal stockée.", "Немає збережених рядків журналу.", "Nu sunt linii de jurnal stocate.", "Nessuna riga di log memorizzata.", "No hay líneas de registro guardadas.", "Sem linhas de registo guardadas.", "Nenhuma linha de log armazenada.", "没有已存储的日志行。"},
	kDiagFrom:       {"Report from", "Jelentés ideje", "Bericht vom", "Rapport du", "Звіт від", "Raport din", "Rapporto del", "Informe del", "Relatório de", "Relatório de", "报告时间"},
	kDiagOlder:      {"Earlier reports", "Korábbi jelentések", "Frühere Berichte", "Rapports précédents", "Попередні звіти", "Rapoarte anterioare", "Rapporti precedenti", "Informes anteriores", "Relatórios anteriores", "Relatórios anteriores", "较早的报告"},
	kDiagNone:       {"No diagnostics received yet.", "Még nem érkezett diagnosztika.", "Noch keine Diagnose empfangen.", "Aucun diagnostic reçu pour l'instant.", "Діагностику ще не отримано.", "Nu s-a primit încă nicio diagnosticare.", "Nessuna diagnostica ancora ricevuta.", "Aún no se ha recibido ningún diagnóstico.", "Ainda não foi recebido nenhum diagnóstico.", "Nenhum diagnóstico recebido ainda.", "尚未收到诊断。"},
	kDiagOff:        {"The owner of this box has not shared the network diagnostics.", "A doboz gazdája nem osztotta meg a hálózati diagnosztikát.", "Der Besitzer dieser Box hat die Netzwerkdiagnose nicht freigegeben.", "Le propriétaire de ce boîtier n'a pas partagé le diagnostic réseau.", "Власник пристрою не поділився діагностикою мережі.", "Proprietarul acestei cutii nu a partajat diagnosticarea rețelei.", "Il proprietario di questo box non ha condiviso la diagnostica di rete.", "El propietario de esta caja no ha compartido el diagnóstico de red.", "O proprietário desta caixa não partilhou o diagnóstico de rede.", "O dono desta caixa não compartilhou o diagnóstico de rede.", "此设备的所有者未共享网络诊断。"},
	kRemote:         {"Remote control", "Távoli irányítás", "Fernsteuerung", "Commande à distance", "Віддалене керування", "Control de la distanță", "Controllo remoto", "Control remoto", "Controlo remoto", "Controle remoto", "远程控制"},
	kRemoteHint:     {"The box picks up commands within about a minute.", "A doboz körülbelül egy percen belül átveszi a parancsot.", "Die Box holt Befehle in etwa einer Minute ab.", "Le boîtier récupère les commandes en une minute environ.", "Пристрій забирає команди приблизно за хвилину.", "Cutia preia comenzile în aproximativ un minut.", "Il box ritira i comandi entro circa un minuto.", "La caja recoge los comandos en aproximadamente un minuto.", "A caixa recolhe os comandos em cerca de um minuto.", "A caixa busca os comandos em cerca de um minuto.", "设备约在一分钟内取走命令。"},
	kRemoteOff:      {"The owner of this box has not allowed remote control.", "A doboz gazdája nem engedélyezte a távoli irányítást.", "Der Besitzer dieser Box hat die Fernsteuerung nicht erlaubt.", "Le propriétaire de ce boîtier n'a pas autorisé la commande à distance.", "Власник пристрою не дозволив віддалене керування.", "Proprietarul acestei cutii nu a permis controlul de la distanță.", "Il proprietario di questo box non ha consentito il controllo remoto.", "El propietario de esta caja no ha permitido el control remoto.", "O proprietário desta caixa não permitiu o controlo remoto.", "O dono desta caixa não permitiu o controle remoto.", "此设备的所有者未允许远程控制。"},
	kCmdSpeedtest:   {"Run a speed test", "Sebességmérés indítása", "Geschwindigkeitstest starten", "Lancer un test de débit", "Запустити тест швидкості", "Pornește un test de viteză", "Avvia un test di velocità", "Iniciar una prueba de velocidad", "Iniciar um teste de velocidade", "Iniciar um teste de velocidade", "运行测速"},
	kCmdDiagnostics: {"Send fresh network diagnostics", "Friss hálózati diagnosztika küldése", "Neue Netzwerkdiagnose senden", "Envoyer un nouveau diagnostic réseau", "Надіслати свіжу діагностику мережі", "Trimite o diagnosticare nouă a rețelei", "Invia una nuova diagnostica di rete", "Enviar un diagnóstico de red nuevo", "Enviar um diagnóstico de rede novo", "Enviar um diagnóstico de rede novo", "发送最新网络诊断"},
	kCmdUpload:      {"Upload now", "Azonnali feltöltés", "Jetzt hochladen", "Envoyer maintenant", "Надіслати зараз", "Trimite acum", "Invia ora", "Enviar ahora", "Enviar agora", "Enviar agora", "立即上传"},
	kCommands:       {"Commands", "Parancsok", "Befehle", "Commandes", "Команди", "Comenzi", "Comandi", "Comandos", "Comandos", "Comandos", "命令"},
	kResult:         {"Result", "Eredmény", "Ergebnis", "Résultat", "Результат", "Rezultat", "Risultato", "Resultado", "Resultado", "Resultado", "结果"},
	kServerID:       {"Ookla server ID (optional)", "Ookla szerver-ID (nem kötelező)", "Ookla-Server-ID (optional)", "ID du serveur Ookla (facultatif)", "ID сервера Ookla (необов’язково)", "ID server Ookla (opțional)", "ID server Ookla (facoltativo)", "ID del servidor Ookla (opcional)", "ID do servidor Ookla (opcional)", "ID do servidor Ookla (opcional)", "Ookla 服务器 ID（可选）"},
	kQueued:         {"Command queued.", "Parancs sorba állítva.", "Befehl eingereiht.", "Commande mise en file d'attente.", "Команду поставлено в чергу.", "Comandă pusă în coadă.", "Comando in coda.", "Comando en cola.", "Comando em fila.", "Comando na fila.", "命令已排队。"},
	kCmdRefused:     {"Refused: remote control is off, the command is not allowed, or 20 commands already wait.", "Elutasítva: a távoli irányítás ki van kapcsolva, a parancs nem engedélyezett, vagy már 20 parancs vár.", "Abgelehnt: Fernsteuerung aus, Befehl nicht erlaubt oder bereits 20 Befehle wartend.", "Refusé : commande à distance désactivée, commande non autorisée ou 20 commandes déjà en attente.", "Відхилено: віддалене керування вимкнене, команда не дозволена або вже чекають 20 команд.", "Refuzat: controlul de la distanță este oprit, comanda nu este permisă sau așteaptă deja 20 de comenzi.", "Rifiutato: controllo remoto disattivato, comando non consentito o già 20 comandi in attesa.", "Rechazado: el control remoto está desactivado, el comando no está permitido o ya esperan 20 comandos.", "Recusado: o controlo remoto está desligado, o comando não é permitido ou já aguardam 20 comandos.", "Recusado: o controle remoto está desligado, o comando não é permitido ou já há 20 comandos aguardando.", "已拒绝：远程控制已关闭、命令不被允许，或已有 20 条命令在等待。"},
	kCrossSite:      {"Refused: the form must be sent from this page.", "Elutasítva: az űrlapot erről az oldalról kell küldeni.", "Abgelehnt: Das Formular muss von dieser Seite gesendet werden.", "Refusé : le formulaire doit être envoyé depuis cette page.", "Відхилено: форму треба надсилати з цієї сторінки.", "Refuzat: formularul trebuie trimis de pe această pagină.", "Rifiutato: il modulo deve essere inviato da questa pagina.", "Rechazado: el formulario debe enviarse desde esta página.", "Recusado: o formulário tem de ser enviado a partir desta página.", "Recusado: o formulário deve ser enviado desta página.", "已拒绝：表单必须从本页面提交。"},
	kState:          {"State", "Állapot", "Zustand", "État", "Стан", "Stare", "Stato", "Estado", "Estado", "Estado", "状态"},
}

// lang is one of the 11 languages by index.
type lang int

func (l lang) code() string { return langs[l] }

func (l lang) t(k key) string { return texts[k][l] }

// pickLang takes ?lang= when it names one of the languages, else the first of Accept-Language
// that does, else English.
func pickLang(query string, accept string) lang {
	if l, ok := langOf(query); ok {
		return l
	}
	for _, part := range strings.Split(accept, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		tag = strings.ToLower(tag)
		if l, ok := langOf(tag); ok {
			return l
		}
		if base, _, found := strings.Cut(tag, "-"); found {
			if l, ok := langOf(base); ok {
				return l
			}
		}
	}
	return 0
}

func langOf(code string) (lang, bool) {
	for i, c := range langs {
		if c == code {
			return lang(i), true
		}
	}
	return 0, false
}

// keyNames are the names the templates use for the keys.
var keyNames = [numKeys]string{kTitle: "title", kSearch: "search", kPlaceholder: "placeholder", kBox: "box",
	kName: "name", kCase: "case", kISP: "isp", kCustomer: "customer", kLastSeen: "last_seen", kVersion: "version",
	kNone: "none", kBack: "back", kTests: "tests", kRecent: "recent", kCSV: "csv", kTime: "time", kEngine: "engine",
	kDown: "down", kUp: "up", kServer: "server", kStatus: "status", kAll: "all", kWithResult: "with_result",
	kWithout: "without", kFrom: "from", kUntil: "until", kFilter: "filter", kChart: "chart", kNoRows: "no_rows",
	kLogin: "login", kNoPassword: "no_password", kBusy: "busy", kLocked: "locked", kNotFound: "not_found",
	kLanguage: "language", kShown: "shown",
	kAvgDown:        "avg_down",
	kAvgUp:          "avg_up",
	kAvgPing:        "avg_ping",
	kContract:       "contract",
	kBelow:          "below",
	kDays:           "days",
	kDiag:           "diag",
	kDiagFrom:       "diag_from",
	kDiagOlder:      "diag_older",
	kDiagNone:       "diag_none",
	kDiagOff:        "diag_off",
	kRemote:         "remote",
	kRemoteHint:     "remote_hint",
	kRemoteOff:      "remote_off",
	kCmdSpeedtest:   "cmd_speedtest",
	kCmdDiagnostics: "cmd_diagnostics",
	kCmdUpload:      "cmd_upload",
	kCommands:       "commands",
	kResult:         "result",
	kServerID:       "server_id",
	kQueued:         "queued",
	kCmdRefused:     "cmd_refused",
	kCrossSite:      "cross_site",
	kState:          "state",
	kConflicts:      "conflicts",
	kWaitHint:       "wait_hint",
	kArrived:        "arrived",
	kStoredUp:       "stored_up",
	kOnServer:       "on_server",
	kAudit:          "audit",
	kAuditNone:      "audit_none",
	kChain:          "chain",
	kOpened:         "opened",
	kSource:         "source",
	kRecords:        "records",
	kCurrent:        "current",
	kClosed:         "closed",
	kRotated:        "rotated",
	kAuditConflict:  "audit_conflict",
	kConflictHint:   "conflict_hint",
	kChainHint:      "chain_hint",
	kRefusedN:       "refused_n",
	kStoredVer:      "stored_version",
	kOtherVer:       "other_version",
	kLogs:           "logs",
	kLevel:          "level",
	kComponent:      "component",
	kLogsNone:       "logs_none",
}

// byName is the text of a template's key name in l; an unknown name is a programming error and
// shows as the name itself (TestTemplatesUseKnownKeys finds it).
func (l lang) byName(name string) string {
	for k, n := range keyNames {
		if n == name {
			return texts[k][l]
		}
	}
	return name
}
