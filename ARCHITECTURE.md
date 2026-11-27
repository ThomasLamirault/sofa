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
        Kanban["Board Kanban (6 colonnes + drag-and-drop)"]
        ConfigUI["Panneau Config (Profils IA, Skills, DeployTargets, Vault)"]
        Terminal["Terminal interactif (xterm.js)"]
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

    Kanban <-->|REST / SSE| API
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
| `internal/board` | CRUD boards, colonnes, tickets, tags, filtres, transitions manuelles et validations métier. |
| `internal/orchestrator` | Workflows et Activities Temporal (`TicketWorkflow`, `RunStageActivity`), file prioritaire par colonne et gestion de concurrence. |
| `internal/runner` | Interface `AgentRunner`, driver `pi` (`creack/pty`), génération du `PI_CODING_AGENT_DIR` isolé par run (providers/Ollama), redaction temps réel des secrets, buffer PTY multi-clients WebSocket. |
| `internal/workspace` | Préparation de workspaces Git isolés par ticket (clone ou `git worktree` sur branche `sofa/<id>-<slug>`), stockage des artefacts hors repo (`~/.sofa/tickets/<id>/artifacts/`). |
| `internal/gitops` | Commits de branche, push distant et création/mise à jour de Pull Request GitHub en mode Draft (via token GitHub issu d'OpenBao). Jamais d'auto-merge sur `main`. |
| `internal/vault` | Client OpenBao : initialisation, déverrouillage Shamir (1 clé, seuil 1), CRUD secrets KV v2, matérialisation temporaire (`chmod 600`) de clés SSH nettoyées en fin de run. |
| `internal/skills` | Scan de racines locales configurables pour découvrir les dossiers contenant un `SKILL.md` et leurs métadonnées (nom, description). |
| `internal/deploy` | Modèle et validation des `DeployTarget` (`ssh`, `lightsail`, `docker-host`, `custom`), assemblage du contexte de déploiement et gate de confirmation humaine. |
| `internal/storage` | Accès PostgreSQL (`pgx` + SQL explicite) et migrations versionnées. |
| `internal/server` | Serveur HTTP (REST JSON + SSE événements temps réel du board + WebSocket PTY) et distribution de la SPA via `go:embed`. |

### 3.2 Frontend SPA (`web/`)

- **Stack** : React, TypeScript, Tailwind CSS, Vite, `@dnd-kit` (drag-and-drop), `xterm.js` + `@xterm/addon-fit` (terminal).
- **Layout principal** :
  - **Barre supérieure** : filtres rapides (dépôt Git, tags libres avec autocomplétion, priorité, statut d'agent), statut OpenBao (verrouillé/déverrouillé), lien vers Temporal UI, accès au panneau de configuration.
  - **Board Kanban** : 6 colonnes fixes (`Draft`, `Design`, `Implement`, `Test`, `Deploy`, `Done`). En-tête de colonne affichant le profil IA assigné, la limite de concurrence (`1/1`) et un accès rapide à la config de la colonne.
  - **Cartes tickets** : titre, badge priorité (`High`/`Medium`/`Low`), tags, dépôt Git, badge d'état d'exécution (`queued`, `running`, `waiting_input`, `ready`, `failed`, `cancelled`), badges de couverture (`Code %` / `Func x/y` dès `Test`), et bouton **Relancer** si besoin.
  - **Tiroir Terminal (bas d'écran, redimensionnable)** : s'attache au ticket sélectionné, affiche le vrai TUI `pi` via WebSocket PTY, reste interactif tant que le ticket reste dans la colonne, et affiche les onglets rapides vers les artefacts (`design.md`, `implementation.md`, `test-report.md`, `deploy-report.md`, `final-report.md`).
- **Panneau de configuration** :
  - **Profils IA** : nom, runner (`pi`), provider + modèle (auto-découverte Ollama `/api/tags`), référence secret OpenBao pour la clé API/OAuth, niveau `thinking`, budget/limite de tokens, racines de skills + cases à cocher par skill, secrets OpenBao autorisés, prompt système additionnel.
  - **Colonnes** : profil IA assigné par nom, prompt d'étape éditable, concurrence max, timeout d'activité.
  - **Cibles de déploiement (`DeployTarget`)** : nom, type, paramètres connexion, instructions build/deploy, secrets OpenBao liés, confirmation humaine activée/désactivée.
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

---

## 5. Contrat des 6 étapes & Artefacts

Les artefacts d'un ticket sont stockés hors du repo Git cible dans `~/.sofa/tickets/<id>/runs/<stage-run-id>/artifacts/` et indexés dans PostgreSQL. Chaque `StageRun` conserve son propre snapshot consultable dans l'historique, le **dernier `StageRun`** de chaque étape faisant foi pour les badges de la carte et le handoff vers les étapes suivantes.

| Étape | Déclenchement IA | Entrées clés | Sorties attendues |
| :--- | :--- | :--- | :--- |
| **Draft** | Aucun | Saisie libre utilisateur | Ticket configuré (titre, description, priorité, tags, repo Git, cible deploy optionnelle). |
| **Design** | Profil IA de `Design` | Ticket + repo (lecture) | `design.md` (spécification, domain design, exigences vérifiables) après Q&A dans le terminal. |
| **Implement** | Profil IA de `Implement` | Ticket + `design.md` (+ `test-report.md` si retour arrière) | Commits sur branche `sofa/<id>-<slug>`, revue de code, `implementation.md`, push + Draft PR GitHub (si token configuré). |
| **Test** | Profil IA de `Test` | Ticket + `design.md` + branche courante | Exécution des tests, `test-report.md`, `test-metrics.json` (`tests_passed`, `tests_failed`, `code_coverage_pct`, `functional_checks[]` face à `design.md`). |
| **Deploy** | Profil IA de `Deploy` | Ticket + branche + `DeployTarget` + secrets scopés | Confirmation humaine (si activée), build, artefact, déploiement, `deploy-report.md`. |
| **Done** | Optionnel (profil IA de `Done` ou fallback déterministe Go) | Tous les artefacts + commits/PR + tokens consommés | `final-report.md` consolidé, consultable dans la fiche ticket et exportable en Markdown. |

---

## 6. Sécurité & OpenBao

- **Stockage** : OpenBao tourne en mode persistant (`KV v2` monté sur `secret/sofa/`). Aucune valeur secrète n'est stockée dans PostgreSQL ni dans les fichiers du repo.
- **Déverrouillage** : initialisation Shamir simple (1 clé, seuil 1). Après un redémarrage Docker, l'UI SoFa affiche un bandeau/écran de déverrouillage ; un helper CLI `sofa unseal` permet aussi de lire la clé depuis le Keychain macOS.
- **Moindre privilège** : un profil IA ou une `DeployTarget` ne reçoit que les chemins de secrets explicitement cochés dans sa configuration.
- **Clés SSH** : matérialisées en fichier temporaire `0600` (associé à `GIT_SSH_COMMAND` / `SOFA_SSH_KEY_PATH`) et supprimées systématiquement via `defer` à la fin du run ou sur annulation.
- **Redaction** : un filtre en streaming remplace toutes les valeurs secrètes injectées par `[REDACTED]` avant persistance des logs de session et diffusion sur l'historique.

---

## 7. Modèle de données PostgreSQL (vue logique)

- `boards` (`id`, `name`, `created_at`) — prêt pour le multi-board ultérieur, 1 board par défaut en v1.
- `columns` (`id`, `board_id`, `stage_key`, `position`, `ai_profile_id`, `stage_prompt`, `max_concurrency`, `timeout_seconds`).
- `ai_profiles` (`id`, `name`, `runner_type`, `provider`, `model`, `base_url`, `api_key_secret_path`, `thinking_level`, `max_tokens_budget`, `system_prompt`, `selected_skills_json`, `allowed_secret_paths_json`).
- `skill_roots` (`id`, `path`, `label`).
- `deploy_targets` (`id`, `name`, `target_type`, `config_json`, `instructions`, `require_confirmation`, `allowed_secret_paths_json`, `default_repo_url`).
- `tickets` (`id`, `board_id`, `column_id`, `title`, `description`, `priority`, `tags_json`, `repo_source`, `branch_name`, `pr_url`, `deploy_target_id`, `execution_status`, `temporal_workflow_id`, `column_entered_at`, `archived_at`, `created_at`, `updated_at`).
- `stage_runs` (`id`, `ticket_id`, `stage_key`, `ai_profile_id`, `session_id`, `status`, `tokens_in`, `tokens_out`, `started_at`, `ended_at`, `error_message`).
- `ticket_artifacts` (`id`, `ticket_id`, `stage_run_id`, `kind`, `file_path`, `summary_json`, `updated_at`).

---

## 8. Structure cible du dépôt `SoFa`

```text
SoFa/
├── ARCHITECTURE.md
├── PLAN.md
├── GLOSSARY.md                  # Langage ubiquitaire (domain-modeling)
├── docs/
│   └── adr/                     # Architecture Decision Records
├── cmd/
│   └── sofa/                    # Point d'entrée CLI & serveur Go (serve, unseal)
├── internal/
│   ├── board/
│   ├── orchestrator/
│   ├── runner/
│   ├── workspace/
│   ├── gitops/
│   ├── vault/
│   ├── skills/
│   ├── deploy/
│   ├── storage/
│   └── server/
├── extensions/
│   └── pi-sofa-bridge/          # Micro-extension pi pour remontée d'état & tokens
├── migrations/                  # Migrations SQL PostgreSQL
├── deploy/
│   └── docker/
│       └── docker-compose.yml   # PostgreSQL, Temporal + UI, OpenBao
├── web/                         # Frontend React + TypeScript + Tailwind + xterm.js
└── Makefile
```
