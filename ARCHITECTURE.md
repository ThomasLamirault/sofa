# Architecture — SoFa (Software Factory)

## 1. Vision & Principes directeurs

**SoFa (Software Factory)** est un orchestrateur de développement assisté par IA inspiré d'un tableau Kanban (type Trello), piloté par un backend **Go**, orchestré par **Temporal**, sécurisé par **OpenBao**, et doté d'un terminal interactif temps réel embarqué sous le tableau.

Principes fondamentaux :
1. **Contrôle humain total sur les transitions** : l'utilisateur déplace manuellement chaque ticket d'une étape à l'autre. SoFa ne déplace jamais une carte automatiquement, même en cas d'échec ou de fin d'exécution.
2. **Exécution fiable et résiliente** : Temporal gère les timeouts, heartbeats, reprises après erreur technique et l'historique complet de chaque ticket.
3. **Expérience agent native** : plutôt que de réécrire une boucle d'agent en Go, SoFa expose une interface `AgentRunner` pluggable dont le premier driver pilote **`pi` CLI** dans un vrai PTY relié à `xterm.js`.
4. **Dépôt cible propre** : chaque ticket travaille dans un workspace Git isolé sur sa propre branche ; les artefacts de conception, tests et déploiement sont stockés par SoFa hors de l'arbre Git du projet.
5. **Zéro secret en clair hors du Vault** : tous les secrets (clés API LLM, tokens GitHub, clés SSH, credentials AWS/Lightsail) vivent dans **OpenBao** et sont injectés de façon strictement scopée au moment de l'exécution, avec masquage automatique dans les logs.

---

## 2. Topologie d'exécution

SoFa cible d'abord un usage **mono-utilisateur local ou self-hosted** :

- **Hôte local (macOS / Linux)** : le binaire Go `sofa` tourne nativement sur l'hôte afin d'accéder directement :
  - aux dossiers locaux de skills (ex : `/Users/thomaslamirault/.gemini/config/skills`),
  - au binaire `pi` et aux outils système (`git`, `ssh`, toolchains de build/test),
  - aux modèles locaux (**Ollama** sur `localhost:11434`),
  - au Keychain macOS (helper optionnel `sofa unseal`).
- **Docker Compose (`deploy/docker/docker-compose.yml`)** : héberge les services d'infrastructure stateful :
  - **PostgreSQL 16** : bases `temporal`, `temporal_visibility` et `sofa`,
  - **Temporal Server** + **Temporal Web UI**,
  - **OpenBao** (stockage persistant Raft/fichier, moteur KV v2).

```mermaid
flowchart TB
    subgraph Browser["Navigateur (SPA React + TypeScript + Tailwind)"]
        ManagerBar["Factory Manager (barre transverse + propositions)"]
        Kanban["Board Kanban (6 colonnes + drag-and-drop + compteurs statuts)"]
        ProjectsUI["Onglet Projets (Repo + Deploy Config + Transition Gates + Vault Vars)"]
        ConfigUI["Paramètres (Profils IA, Colonnes, Factory Manager, Vault)"]
        Terminal["Terminal interactif partagé (xterm.js — Ticket ou Manager)"]
    end

    subgraph Host["Hôte local — Binaire Go (sofa)"]
        API["API HTTP REST + WebSocket PTY + go:embed SPA"]
        Orchestrator["Worker Temporal & Scheduler prioritaire"]
        Runner["AgentRunner (Driver pi + creack/pty + Redactor)"]
        Bridge["Endpoint callback local (pi-sofa-bridge)"]
        Workspace["Gestionnaire Workspaces Git & Artefacts (~/.sofa)"]
        VaultClient["Client OpenBao (KV v2 + Unseal + SSH temp)"]
        PiProc["Sous-processus pi (TUI + -e sofa-bridge + --skill)"]
        Ollama["Ollama local (optionnel)"]
    end

    subgraph Docker["Docker Compose (Infra)"]
        PG[("PostgreSQL 16 (sofa + temporal)")]
        Temporal["Temporal Server + Web UI"]
        OpenBao[("OpenBao (KV v2 persistant)")]
    end

    subgraph External["Externe"]
        GitHub["GitHub (Repos + Draft PR)"]
        LLMs["Providers LLM (Anthropic, OpenAI, etc.)"]
        Targets["Cibles Deploy (VM SSH, Lightsail, Docker)"]
    end

    ManagerBar <-->|REST / SSE| API
    Kanban <-->|REST / SSE| API
    ProjectsUI <-->|REST| API
    ConfigUI <-->|REST| API
    Terminal <-->|WebSocket PTY| API

    API --> PG
    API --> Temporal
    API --> VaultClient
    Orchestrator <--> Temporal
    Orchestrator --> Runner
    Orchestrator --> Workspace
    Runner --> PiProc
    PiProc -->|Events état & tokens| Bridge
    Bridge --> Orchestrator
    Bridge --> API
    VaultClient <--> OpenBao
    PiProc --> Ollama
    PiProc --> LLMs
    PiProc --> Targets
    Workspace <--> GitHub
```

---

## 3. Composants majeurs

### 3.1 Backend Go (`cmd/sofa`, `internal/...`)

| Package | Responsabilité |
| :--- | :--- |
| `internal/board` | CRUD boards, colonnes, tickets, projets (`ProjectDeploymentConfig`, `TransitionGate`), Factory Manager, tags, filtres et validations métier. |
| `internal/orchestrator` | Workflows et Activities Temporal (`TicketWorkflow`, `FactoryManagerWorkflow`, `RunStageActivity`, `EvaluateTransitionGate`, `RunFactoryManagerCheck`), file prioritaire par colonne et gestion de concurrence. |
| `internal/gate` | Évaluateurs de **Transition Gates** (moteur local ONNX **Laya** et moteur LLM `agent_profile`) avec seuils de confiance et anti-boucle. |
| `internal/runner` | Interface `AgentRunner`, driver `pi` (`creack/pty`), génération du `PI_CODING_AGENT_DIR` isolé par run (providers/Ollama), redaction temps réel des secrets (formes brutes et échappées JSON), buffer PTY multi-clients WebSocket. |
| `internal/workspace` | Préparation de workspaces Git isolés par ticket (`git worktree` sur branche `sofa/<id>-<slug>`), stockage des artefacts hors repo (`~/.sofa/tickets/<id>/runs/<run-id>/artifacts/`), et runs du Factory Manager (`~/.sofa/manager/runs/<run-id>/`). |
| `internal/gitops` | Commits de branche, push distant et création/mise à jour de Pull Request GitHub en mode Draft (via token GitHub issu d'OpenBao). Jamais d'auto-merge sur `main`. |
| `internal/vault` | Client OpenBao : initialisation, déverrouillage Shamir (1 clé, seuil 1), CRUD secrets KV v2 et variables de projet. |
| `internal/skills` | Scan de racines locales configurables (`SKILL.md`) et construction du prompt d'activation obligatoire des skills sélectionnés (`BuildActiveSkillsPrompt`). |
| `internal/deploy` | Assemblage du runtime de déploiement depuis la `deployment_config` du Projet, matérialisation temporaire (`chmod 600`) de clés SSH, et rédaction complète des secrets Vault (bruts et échappés JSON) avant et après sérialisation. |
| `internal/storage` | Accès PostgreSQL (`pgx` + SQL explicite), migrations versionnées (`0001`–`0010`) et garde-fou `ResetForTest` réservé aux bases `*_test`. |
| `internal/server` | Serveur HTTP (REST JSON + SSE temps réel + WebSocket PTY), exécution d'étapes avec confirmation humaine côté serveur pour `Deploy`, Factory Manager hybride, et distribution de la SPA via `go:embed`. |

### 3.2 Frontend SPA (`web/`)

- **Stack** : React, TypeScript, Tailwind CSS, Vite, `@dnd-kit` (drag-and-drop), `xterm.js` + `@xterm/addon-fit` (terminal).
- **Layout principal** :
  - **Barre supérieure** : onglet **Projects** (juste à côté de **New Ticket**), filtres rapides (projet, dépôt Git, tags libres, priorité, statut d'agent), statut OpenBao (verrouillé/déverrouillé), thème clair/sombre, lien vers Temporal UI, accès aux archives et aux paramètres.
  - **Bandeau Factory Manager** : barre horizontale repliable au-dessus des 6 colonnes affichant le statut d'audit, le bouton **Run now**, l'accès au terminal interactif partagé, et la liste des propositions en attente (approbation unitaire ou en masse, rejet avec suppression par empreinte).
  - **Board Kanban** : 6 colonnes fixes (`Draft`, `Design`, `Implement`, `Test`, `Deploy`, `Done`). Chaque colonne affiche son profil IA assigné, la concurrence, le total de tickets et des badges détaillés par statut (`running`, `queued`, `waiting_input`, `ready`, `failed`, etc.). Un bouton flottant en bas à droite permet de remonter en haut de page.
  - **Cartes tickets** : titre, badge priorité (`High`/`Medium`/`Low`), tags (incluant `Needs review` / `manager cancellation`), projet/dépôt Git, badge d'état d'exécution, badges de couverture (`Code %` / `Func x/y` dès `Test`), et bouton **Relancer**.
  - **Tiroir Terminal (bas d'écran, redimensionnable, auto-scroll au clic)** : partagé entre le ticket sélectionné et le Factory Manager, affiche le vrai TUI `pi` via WebSocket PTY, un bandeau d'approbation de déploiement lorsque `waiting_input` bloque `Deploy`, et les onglets rapides vers les artefacts (`design.md`, `implementation.md`, `test-report.md`, `deploy-report.md`, `final-report.md`) ou `audit-report.md`.
- **Onglet Projets** : création/édition de projets (dépôt Git local/distant, description, **configuration de déploiement inline** — type, paramètres connexion, instructions, confirmation humaine, secrets Vault autorisés —, **Transition Gates** par étape, et variables Vault du projet).
- **Panneau de paramètres** :
  - **Profils IA** : nom, runner (`pi`), provider + modèle (auto-découverte Ollama `/api/tags`), référence secret OpenBao pour la clé API/OAuth, niveau `thinking`, budget/limite de tokens, racines de skills + cases à cocher par skill, secrets OpenBao autorisés, prompt système additionnel.
  - **Colonnes** : profil IA assigné par nom, prompt d'étape éditable, concurrence max, timeout d'activité.
  - **Factory Manager** : activation, profil IA assigné, intervalle d'audit périodique, audit automatique à l'entrée en `Done`, prompt système additionnel.
  - **Vault (OpenBao)** : initialisation / déverrouillage Shamir, gestion CRUD des secrets.

---

## 4. Orchestration Temporal & Cycle de vie d'un Ticket

### 4.1 Workflow par ticket (`TicketWorkflow`)

- Dès qu'un ticket quitte `Draft`, SoFa démarre un **Workflow Temporal long-running** identifié par `ticket-<id>` qui reste actif jusqu'à l'**archivage** du ticket (un ticket en `Done` peut être rouvert et glissé vers n'importe quelle étape).
- Chaque drag-and-drop manuel envoie un **Temporal Signal** (`StageMovedSignal`) au workflow :
  - Si une Activity d'étape est en cours, le workflow **annule proprement** le contexte de l'Activity (SIGINT/SIGTERM au process `pi` + nettoyage des clés SSH temporaires) avant d'enchaîner sur la nouvelle étape.
  - Les retours arrière (ex : `Test` → `Implement`, ou réouverture depuis `Done` vers n'importe quelle étape) créent un nouveau `StageRun` avec une session fraîche tout en conservant le `Workspace` + la branche Git existants (`sofa/<id>-<slug>` et même Draft PR) ainsi que l'historique complet, et en injectant les derniers artefacts de référence (ex : `test-report.md`) dans le contexte de l'étape cible.
  - Un retour vers `Draft` met le workflow en pause sans lancer d'agent.
  - L'**archivage** (`ArchiveTicketSignal`), déclenchable depuis **n'importe quelle étape**, annule proprement tout `StageRun` actif, nettoie le `Workspace` Git local, clôture définitivement le workflow et place le ticket en **lecture seule permanente** dans le **panneau Archives / Historique** (artefacts, runs et rapport final conservés).
- **File prioritaire par colonne** : un coordinateur de slots par colonne (concurrence configurable, défaut = 1) attribue l'exécution selon l'ordre `High > Medium > Low` puis date d'entrée dans la colonne (FIFO), **sans préempter** un ticket déjà en cours.
- **Timeouts, Heartbeats & Retries** :
  - Pendant qu'un agent attend une saisie humaine (`waiting_input` signalé par `pi-sofa-bridge`), l'Activity maintient son heartbeat et suspend le décompte du timeout d'exécution.
  - En cas de panne technique (crash process, coupure réseau, rate-limit API), Temporal applique la politique de retry et relance `pi` avec le même `--session-id` afin de reprendre la conversation sans perte de contexte.
  - Le dialogue complémentaire dans le terminal après `ready`/`failed` fait toujours partie du **même `StageRun`** ; seul le bouton **Relancer** ou une nouvelle entrée dans la colonne ouvre un nouveau `StageRun`.

### 4.2 Couplage `pi` CLI + Micro-extension `pi-sofa-bridge`

Au lancement d'un `StageRun`, le driver `pi` :
1. Crée/prépare un `PI_CODING_AGENT_DIR` dédié au profil IA (incluant la configuration endpoint/modèle si Ollama ou provider custom).
2. Résout les secrets OpenBao autorisés, les passe en variables d'environnement (et fichiers SSH `0600` temporaires) et enregistre leurs valeurs dans le `SecretRedactor` du PTY.
3. Démarre `pi` dans un PTY avec :
   - `--provider <p> --model <m> --thinking <t>`
   - `--no-skills` + `--skill <path>` pour chaque skill coché sur le profil IA
   - `--session-id <stage-run-id> --session-dir ~/.sofa/tickets/<id>/sessions`
   - `--append-system-prompt <stage-and-profile-prompt>`
   - `-e <path>/pi-sofa-bridge.ts`
4. L'extension `pi-sofa-bridge` observe les événements de session `pi` et notifie le backend Go sur un endpoint loopback protégé par un token éphémère par run (`working`, `waiting_input`, `ready`, compteurs de tokens).
5. Une fois le tour terminé (`ready` ou `failed`), la session reste attachée/reprise dans le terminal tant que le ticket demeure dans la colonne afin de permettre des échanges complémentaires.
6. Les skills sélectionnés sur le profil sont non seulement transmis via `--skill <path>`, mais leurs contenus `SKILL.md` et une directive d'activation obligatoire sont aussi embarqués dans le prompt système et le prompt initial afin de garantir leur exécution effective.

### 4.3 Supervision globale (`FactoryManagerWorkflow`, ADR-0006)

- Un workflow Temporal singleton (`factory-manager`) supervise l'ensemble du Board sur un intervalle configurable, sur signal `TicketEnteredDone` (avec debounce ~10s) ou sur déclenchement manuel (`RunNow`), sans jamais préempter un chat interactif en cours.
- Chaque `ManagerRun` suit une approche **hybride** :
  1. **Collecte déterministe Go (0 token)** : capture les projets, tickets actifs (avec description tronquée et dépôt hérité du projet), branches/worktrees Git + 30 derniers commits et parents de merge sur `main`/`master`, et workflows Temporal actifs. Si le hash d'état n'a pas changé lors d'un tick périodique, l'audit IA est ignoré (0 token). La couche déterministe génère immédiatement les propositions `orphan_cleanup` (branches/worktrees/workflows orphelins) et `archive_ticket` (tickets `Done` ou actifs dont la branche a déjà été mergée dans `main`).
  2. **Audit IA en lecture seule** : si un `AgentProfile` est assigné, une session PTY `pi` fraîche dans `~/.sofa/manager/runs/<run-id>/` lit `snapshot.json`, vérifie les tickets ouverts contre le code actuel sur `main`/`master` dans `local_path` (lecture seule), écrit `audit-report.md` et soumet des propositions structurées (`archive_ticket`, `needs_review`, `orphan_cleanup`) via `pi-sofa-bridge` (`propose_manager_action`).
- **Strictement non destructif** : aucune action destructive n'est exécutée par l'agent ; l'archivage (avec suppression du worktree, de la branche locale et terminaison du workflow Temporal) ou le nettoyage d'orphelins n'a lieu en Go qu'après approbation explicite humaine (unitaire ou en masse).

---

## 5. Contrat des 6 étapes & Artefacts

Les artefacts d'un ticket sont stockés hors du repo Git cible dans `~/.sofa/tickets/<id>/runs/<stage-run-id>/artifacts/` et indexés dans PostgreSQL. Chaque `StageRun` conserve son propre snapshot consultable dans l'historique, le **dernier `StageRun`** de chaque étape faisant foi pour les badges de la carte et le handoff vers les étapes suivantes.

| Étape | Déclenchement IA | Entrées clés | Sorties attendues |
| :--- | :--- | :--- | :--- |
| **Draft** | Aucun | Saisie libre utilisateur | Ticket configuré (titre, description, priorité, tags, Projet lié ou repo Git). |
| **Design** | Profil IA de `Design` | Ticket + repo (lecture) + skills actifs obligatoires | `design.md` (spécification, domain design, exigences vérifiables) après Q&A dans le terminal. |
| **Implement** | Profil IA de `Implement` | Ticket + `design.md` (+ `test-report.md` si retour arrière) | Commits sur branche `sofa/<id>-<slug>`, revue de code, `implementation.md`, push + Draft PR GitHub (si token configuré). |
| **Test** | Profil IA de `Test` | Ticket + `design.md` + branche courante | Exécution des tests, `test-report.md`, `test-metrics.json` (`tests_passed`, `tests_failed`, `code_coverage_pct`, `functional_checks[]` face à `design.md`), création auto de tickets de bug. |
| **Deploy** | Profil IA de `Deploy` | Ticket + branche + `deployment_config` du Projet + secrets scopés | Confirmation humaine forcée côté serveur (si activée), build, artefact, déploiement, `deploy-report.md`. |
| **Done** | Optionnel (profil IA de `Done` ou fallback déterministe Go) | Tous les artefacts + commits/PR + tokens consommés | `final-report.md` consolidé, consultable dans la fiche ticket et exportable en Markdown, + déclenchement d'audit `Done` du Factory Manager. |

---

## 6. Sécurité & OpenBao

- **Stockage** : OpenBao tourne en mode persistant (`KV v2` monté sur `secret/sofa/` et `secret/sofa-projects/`). Aucune valeur secrète n'est stockée dans PostgreSQL ni dans les fichiers du repo.
- **Déverrouillage** : initialisation Shamir simple (1 clé, seuil 1). Après un redémarrage Docker, l'UI SoFa affiche un bandeau/écran de déverrouillage ; un helper CLI `sofa unseal` permet aussi de lire la clé depuis le Keychain macOS.
- **Moindre privilège & isolation Deploy** : un profil IA ou une `deployment_config` de Projet ne reçoit dans son environnement que les secrets explicitement cochés ; aucune étape non-`Deploy` ne reçoit de secrets de déploiement ni de clé SSH.
- **Clés SSH** : matérialisées en fichier temporaire `0600` (associé à `GIT_SSH_COMMAND` / `SOFA_SSH_KEY_PATH`) et supprimées systématiquement via `defer` à la fin du run ou sur annulation.
- **Rédaction complète (défense en profondeur)** :
  - Tous les secrets actuels du Vault (même ceux **absents** d'`allowed_secrets`) sont rédigés en `[REDACTED]` dans les réponses API (`/api/projects`, `/api/deploy-targets`), dans les feuilles de `config` **avant** sérialisation JSON, dans `PromptContext`, `SystemPrompt`, `InitialInput`, dans les artefacts indexés et dans le `SecretRedactor` streaming des logs PTY (`terminal.log`).
  - La rédaction couvre à la fois les formes brutes et les formes échappées JSON (`\u0026`, `\u003c`, `\u003e`, `\"`, `\\`), et les endpoints `POST`/`PATCH` rejettent (`400`) toute configuration contenant une valeur Vault existante.
- **Garde-fou base de test** : `Store.ResetForTest` vérifie `current_database()` et refuse de tronquer toute base dont le nom ne se termine pas par `_test` (`ErrNonTestDatabase`).

---

## 7. Modèle de données PostgreSQL (vue logique)

- `boards` (`id`, `name`, `created_at`) — prêt pour le multi-board ultérieur, 1 board par défaut en v1.
- `columns` (`id`, `board_id`, `stage_key`, `position`, `agent_profile_id`, `stage_prompt`, `max_concurrency`, `timeout_seconds`).
- `agent_profiles` (`id`, `name`, `runner_type`, `provider`, `model`, `base_url`, `api_key_secret_name`, `thinking_level`, `token_budget`, `system_prompt`, `selected_skills`, `allowed_secrets`).
- `skill_roots` (`id`, `path`, `label`).
- `projects` (`id`, `name`, `description`, `repository`, `deployment_config`, `variable_names`, `transition_gates`, `created_at`, `updated_at`).
- `tickets` (`id`, `board_id`, `column_id`, `project_id`, `title`, `description`, `priority`, `tags`, `repository`, `branch_name`, `pr_url`, `test_metrics`, `execution_status`, `gate_needs_review`, `auto_reject_count`, `column_entered_at`, `archived_at`, `created_at`, `updated_at`).
- `stage_runs` (`id`, `ticket_id`, `stage_key`, `agent_profile_id`, `session_id`, `status`, `tokens_in`, `tokens_out`, `started_at`, `ended_at`, `error_message`).
- `ticket_artifacts` (`id`, `ticket_id`, `stage_run_id`, `stage_key`, `kind`, `file_path`, `content`, `created_at`).
- `gate_decisions` (`id`, `ticket_id`, `stage_run_id`, `from_stage`, `to_stage`, `engine`, `verdict`, `confidence`, `reason`, `created_at`).
- `factory_manager_config` (`id`, `enabled`, `agent_profile_id`, `interval_seconds`, `check_on_done`, `system_prompt`, `last_state_hash`, `last_checked_at`, `next_check_at`).
- `manager_runs` (`id`, `trigger`, `trigger_ticket_id`, `status`, `state_hash`, `summary`, `audit_report`, `tokens_in`, `tokens_out`, `error_message`, `started_at`, `finished_at`).
- `manager_proposals` (`id`, `manager_run_id`, `kind`, `status`, `fingerprint`, `title`, `reason`, `ticket_id`, `project_id`, `repository`, `branch_name`, `worktree_path`, `workflow_id`, `metadata`, `created_at`, `resolved_at`).

---

## 8. Structure cible du dépôt `SoFa`

```text
SoFa/
├── ARCHITECTURE.md
├── PLAN.md
├── GLOSSARY.md                  # Langage ubiquitaire (domain-modeling)
├── docs/
│   ├── adr/                     # Architecture Decision Records (0001–0006)
│   └── assets/                  # Visuels & animation SVG live du README
├── cmd/
│   └── sofa/                    # Point d'entrée CLI & serveur Go (serve, unseal)
├── internal/
│   ├── board/
│   ├── deploy/
│   ├── gate/
│   ├── gitops/
│   ├── orchestrator/
│   ├── runner/
│   ├── server/
│   ├── skills/
│   ├── storage/
│   ├── vault/
│   └── workspace/
├── extensions/
│   └── pi-sofa-bridge/          # Micro-extension pi (état, tokens, bug tickets, propositions manager)
├── tools/
│   └── laya-gate/               # Worker ONNX local pour les Transition Gates Laya
├── migrations/                  # Migrations SQL PostgreSQL (0001–0010)
├── deploy/
│   └── docker/
│       └── docker-compose.yml   # PostgreSQL, Temporal + UI, OpenBao
├── web/                         # Frontend React + TypeScript + Tailwind + xterm.js
└── Makefile
```
