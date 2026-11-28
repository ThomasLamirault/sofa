# Plan de livraison — SoFa (Software Factory)

Chaque jalon produit une tranche verticale testable et utilisable de bout en bout.

---

## Jalon 0 — Socle, Modèle de domaine & Infrastructure

**Objectif** : poser les fondations documentaires, le modèle de domaine, le dépôt GitHub public `SoFa`, et la stack d'infrastructure locale prête à démarrer.

- [x] Initialisation du dépôt Git local et rédaction de `ARCHITECTURE.md` et `PLAN.md`.
- [x] Session `domain-modeling` : création de `GLOSSARY.md` (langage ubiquitaire) et des ADRs fondateurs dans `docs/adr/`.
- [x] Création et push sur le dépôt GitHub public `SoFa` (`https://github.com/ThomasLamirault/sofa`).
- [x] `deploy/docker/docker-compose.yml` : PostgreSQL 16 (bases `temporal`, `temporal_visibility`, `sofa`, `sofa_test`), Temporal Server + Web UI, OpenBao persistant (config HCL + volume).
- [x] Scaffold du module Go (`go.mod`, `cmd/sofa`), du frontend (`web/` Vite + React + TS + Tailwind), de l'intégration `go:embed` et du `Makefile` (`make infra-up`, `make dev`, `make build`, `make test`).

**Critère de validation** : `make infra-up` démarre PG + Temporal + OpenBao sains ; `make dev` sert l'API Go `/health` et la coquille React.

---

## Jalon 1 — Persistance & Kanban manuel (sans IA)

**Objectif** : disposer d'un vrai Kanban type Trello persistant avec gestion complète des tickets et filtres.

- [x] Migrations SQL initiales (`boards`, `columns`, `tickets`) + seed du board par défaut avec les 6 colonnes fixes.
- [x] API REST complète pour boards, colonnes et tickets (CRUD, déplacement manuel entre colonnes y compris réouverture depuis `Done`, archivage irréversible, consultation du panneau Archives/Historique, tags libres, priorité `high`/`medium`/`low`, repo Git, filtres).
- [x] UI Kanban React + `@dnd-kit` : drag-and-drop fluide entre les 6 colonnes, création/édition de ticket en `Draft`, archivage + panneau **Archives / Historique** en lecture seule, barre de filtres rapides (repo, tags avec autocomplétion, priorité, statut), vue détail d'un ticket.
- [x] Flux SSE temps réel (`GET /api/events`) pour synchroniser l'état des cartes.
- [x] Tests d'intégration Go sur la couche `server` + `storage` (PostgreSQL réel) et tests UI React (Vitest + RTL).

**Critère de validation** : on peut créer des tickets, les filtrer, les déplacer librement sur les 6 colonnes et retrouver l'état après rechargement/redémarrage.

---

## Jalon 2 — OpenBao (Vault) & Panneau de configuration

**Objectif** : gérer les secrets dans OpenBao, scanner les skills locaux et configurer profils IA, colonnes et cibles de déploiement.

- [x] Client OpenBao (`internal/vault`) : statut sealed/initialized, init Shamir 1 clé, unseal, CRUD KV v2 sous `secret/sofa/`.
- [x] Commande CLI `sofa unseal` (saisie interactive ou lecture Keychain macOS).
- [x] Scanner de skills (`internal/skills`) : gestion des dossiers racines (ex : `/Users/thomaslamirault/.gemini/config/skills`), lecture du frontmatter `SKILL.md`, API de liste des skills disponibles.
- [x] API CRUD `agent_profiles` + proxy de découverte des modèles Ollama locaux (`GET /api/providers/ollama/models`).
- [x] API CRUD `deploy_targets` et mise à jour de configuration par colonne (profil IA par nom, prompt d'étape, concurrence max, timeout).
- [x] UI Panneau de configuration : onglets **Agent Profiles**, **Columns**, **Deploy Targets** et **Vault (OpenBao)** + bandeau d'unseal au démarrage.

**Critère de validation** : création d'un profil Anthropic (clé dans OpenBao) et d'un profil Ollama local avec sélection de `grill-with-docs`, assignation aux colonnes, et redémarrage Docker suivi d'un unseal depuis l'UI.

---

## Jalon 3 — Runner `pi`, PTY interactif & Redaction

**Objectif** : exécuter un agent `pi` configuré par profil IA dans le terminal `xterm.js` sous le Kanban avec suivi d'état fiable.

- [x] Interface `AgentRunner` et driver `pi` (`internal/runner`) : génération du `PI_CODING_AGENT_DIR` isolé (support Ollama + providers natifs), passage des flags (`--provider`, `--model`, `--thinking`, `--no-skills`, `--skill`, `--session-id`, `--append-system-prompt`, `-e`).
- [x] Micro-extension `extensions/pi-sofa-bridge` remontant `working`, `waiting_input`, `ready` et compteurs de tokens vers le backend Go.
- [x] `SecretRedactor` en streaming sur les sorties PTY avant archivage/logs.
- [x] Endpoint WebSocket PTY (`/ws/tickets/:id/terminal`) avec support resize (`rows`/`cols`) et replay du buffer courant lors d'un changement de ticket sélectionné.
- [x] Tiroir Terminal `xterm.js` sous le Kanban : attachement au ticket cliqué, saisie interactive pour répondre aux questions de l'agent, badges d'état temps réel sur les cartes, bouton Relancer et session maintenue interactive post-tour.

**Critère de validation** : lancer un ticket dans `Design` avec `grill-with-docs`, voir l'agent poser ses questions dans le terminal sous le Kanban, y répondre en direct, et voir les badges `running` ↔ `waiting_input` ↔ `ready` basculer en temps réel sans fuite de secret.

---

## Jalon 4 — Orchestration Temporal, File prioritaire & Workspaces Git

**Objectif** : fiabiliser tout le cycle d'exécution avec Temporal, les priorités et l'isolation Git par ticket.

- [x] Gestionnaire de workspaces Git (`internal/workspace`) : clone isolé par ticket, création de la branche `sofa/<id>-<slug>`, réutilisation à travers les étapes et réouverture depuis `Done`, préparation du dossier d'artefacts `~/.sofa/tickets/<id>/runs/<run-id>/artifacts/`, nettoyage workspace à l'archivage.
- [x] Worker Temporal et `TicketWorkflow` long-running (`internal/orchestrator`) :
  - Signals `StageMoved`, `RerunStage`, `ArchiveTicket`,
  - Acquisition/libération de slots de concurrence par colonne selon la priorité (`High > Medium > Low` puis FIFO, non-préemptif),
  - `RunStage` Activity avec heartbeats continus (suspension du timeout pendant `waiting_input`),
  - Politique de retries sur erreurs techniques avec reprise de session `pi` (`--session-id`),
  - Annulation propre lors d'un drag-and-drop ou archivage en cours d'exécution.
- [x] Tests de workflows avec la suite de tests Temporal Go (`testsuite.WorkflowTestSuite`).

**Critère de validation** : empiler 3 tickets de priorités différentes dans une colonne à concurrence 1, vérifier l'ordre d'exécution, simuler un crash process (retry + reprise de session) et un déplacement manuel en cours de run (annulation propre).

---

## Jalon 5 — Contrats des 6 étapes, GitOps & Métriques `Test`

**Objectif** : rendre le pipeline complet `Draft → Design → Implement → Test → Deploy → Done` productif avec handoffs, PR Draft et rapports.

- [x] Prompts d'étapes par défaut et assemblage du contexte de handoff entre étapes (`design.md` → `Implement`, `test-report.md` → retour arrière `Implement`, etc.).
- [x] Module `internal/gitops` : commits de branche, push distant et création/mise à jour automatique de Pull Request GitHub en mode **Draft** (si token GitHub configuré dans OpenBao, jamais d'auto-merge).
- [x] Contrat `Test` : parsing de `test-metrics.json` (tests pass/fail, `% couverture code`, checklist `couverture fonctionnelle` vs `design.md`) et affichage des badges de couverture sur les cartes Kanban.
- [x] Étape `Done` : génération du `final-report.md` consolidé (profil IA optionnel de `Done` avec fallback déterministe Go) + visualisation dans la fiche ticket et lien d'export Markdown.
- [x] Onglets d'artefacts intégrés à la fiche ticket et rapport accessible dans l'Archive.

**Critère de validation** : dérouler un ticket réel de `Draft` à `Done` sur un dépôt de test, vérifier la PR Draft GitHub, un aller-retour `Test` → `Implement`, les badges de couverture et le rapport final `Done`.

---

## Jalon 6 — Déploiement (`DeployTarget`) & Hardening

**Objectif** : déployer de façon sécurisée sur VMs SSH, AWS Lightsail ou hôtes Docker et finaliser la qualité de livraison.

- [x] Support complet des `DeployTarget` (`ssh`, `lightsail`, `docker-host`, `custom`) avec injection de clés SSH temporaires (`chmod 600`, nettoyage garanti même sur annulation/crash).
- [x] Gate de confirmation humaine dans le terminal avant exécution du déploiement (configurable par cible).
- [x] Nettoyage / archivage des workspaces de tickets archivés (en préservant les artefacts).
- [x] Tests d'intégration Go + Temporal + OpenBao + Vitest, audit de redaction des secrets, documentation d'installation et d'utilisation (`README.md`).

**Critère de validation** : déploiement réussi d'un artefact vers une cible SSH/Lightsail de test avec confirmation humaine et zéro trace de secret dans les logs ou le repo.
