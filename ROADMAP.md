# OpsGate – Roadmap

Gestione dei tuoi server, controllabile anche da un'AI, con **backup di cui sai che funzionano**.

Stack: Go (backend) + Next.js (frontend) + PostgreSQL. Licenza Apache 2.0.

## Posizionamento

Non è "un altro pannello Docker". OpsGate è:

1. **MCP-first**: Claude (o qualsiasi client MCP) vede server, container e backup e agisce con approvazione umana per ciò che è pericoloso.
2. **Backup verificati**: ogni backup può essere ripristinato in automatico su una macchina Docker dedicata, con esito e report.
3. **Un solo posto**: inventario SSH, vista Docker/Kubernetes e monitoraggio, anche senza SSH (via SNMP).

### Fuori scopo (per ora)
- Nessun agent proprietario: si usa SSH, SNMP e, se presenti, node_exporter.
- Nessun deploy da Git né PaaS (ci sono già Komodo, Dokploy, Coolify).
- Nessuna gestione multi-tenant.

## Principi

- **Sicuro per default**: credenziali cifrate a riposo, ogni azione nell'audit log, nessun comando privilegiato senza approvazione.
- **Installazione in un comando**: `docker compose up`, nessuna dipendenza esterna oltre a PostgreSQL.
- **Niente limiti artificiali** su MCP: nessun tetto alle richieste; la protezione sta nelle approvazioni, non nei rate limit.
- Ogni file sotto le 1000 righe, moduli piccoli e testabili.

## Milestone

Una sola release pubblica (v1.0) che contiene una versione base di ogni area. Le milestone sono l'ordine di costruzione, non release separate.

### M0 – Fondamenta
- Repo pulito, CI (build, vet, test), Docker image unica (backend + UI).
- Autenticazione utenti, ruoli base (admin / sola lettura).
- Archivio credenziali cifrato (chiavi SSH e password).
- Audit log persistente su PostgreSQL.
- **Fatto quando**: `docker compose up`, login, audit log che registra il login.

### M1 – Inventario e SSH
- Host con gruppi e tag colorati.
- Connessione SSH con chiave **o password**, test di raggiungibilità.
- Esecuzione comandi su uno o più host in parallelo.
- Profili host: *trusted* (tutto senza chiedere, tranne root) e *restricted*.
- Terminale web e log per host nella UI.
- **Fatto quando**: aggiungi un host, esegui un comando su tre host insieme, vedi tutto nell'audit.

### M2 – MCP e approvazioni
- Server MCP (HTTP) con autenticazione a token.
- Tre livelli di strumenti: *lettura*, *esecuzione*, *privilegiato*.
- Coda di approvazione: l'escalation a root richiede conferma umana nella UI, la password sudo la digita la persona.
- Strumenti di inventario e statistiche esposti via MCP.
- **Fatto quando**: da Claude lanci un comando di lettura subito, e un comando con sudo resta in attesa finché lo approvi.

### M3 – Docker e Kubernetes
- Scoperta di container, stack, immagini e volumi via SSH sull'host.
- Stato, log e statistiche dei container; start, stop e restart con approvazione per le azioni distruttive.
- Kubernetes in **sola lettura** (kubeconfig): cluster, nodi, namespace, pod.
- **Fatto quando**: vedi tutti i container di tutti gli host in una vista sola.

### M4 – Backup con restore verificato
- Sorgenti: volumi Docker, dump PostgreSQL e MySQL, cartelle.
- Destinazioni: locale, SFTP, S3-compatibile.
- Pianificazione, retention, cifratura.
- **Verifica**: ripristino automatico su un host Docker dedicato, controllo di integrità (avvio del container, query di prova o checksum), esito *verificato / fallito* e report.
- Strumenti MCP per elencare i backup e lanciare una verifica.
- **Fatto quando**: un backup di un database Postgres viene ripristinato da solo su una macchina di test e il risultato compare nella UI.

### M5 – Monitoraggio
- Raccolta metriche via SSH (CPU, RAM, disco, rete, carico) senza installare nulla.
- **SNMP** per apparati e NAS dove non c'è SSH.
- Supporto opzionale a node_exporter/Prometheus se già presente.
- Storico, soglie e avvisi (email, webhook).
- **Fatto quando**: un NAS senza SSH compare con le sue metriche e un avviso parte al superamento di una soglia.

### M6 – Rilascio 1.0
- Hardening: revisione di sicurezza, test, limiti su input e comandi.
- Documentazione, screenshot e GIF, guida di installazione.
- Immagine pubblicata su GHCR, release con changelog.
- **Fatto quando**: una persona estranea installa e usa OpsGate seguendo solo il README.

## Dopo la 1.0
- Scrittura su Kubernetes (con approvazioni).
- Backup incrementali e verifica pianificata.
- Integrazioni con Proxmox.
- Plugin di notifica (Telegram, Slack, ntfy).
- Supporto a più utenti con permessi per gruppo.

## Rischi e punti aperti

| Rischio | Mitigazione |
|---|---|
| Ambito molto ampio per una sola release | Ogni milestone ha un "fatto quando" chiaro; se M5 slitta, la 1.0 esce senza SNMP. |
| Concorrenza (Komodo, Beszel, Portainer, UsulNet) | Non competere sulla dashboard: puntare su MCP e backup verificato. |
| Sicurezza di un tool che esegue comandi | Audit completo, credenziali cifrate, approvazioni, revisione prima della 1.0. |
| Verifica restore su macchina dedicata | Definire il formato dei controlli per tipo di sorgente (DB, volume) già in M4. |
| Manutenzione | Perimetro ristretto e issue template dal primo giorno. |

## Decisioni da prendere
1. Nome del repo e organizzazione: `FMDigitech/opsgate`.
2. Cifratura delle credenziali: chiave di installazione o integrazione con un secret store.
3. Come si autenticano i client MCP (token statici o OAuth).
4. Quali database supporta la verifica in M4 (partire da PostgreSQL).
