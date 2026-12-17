#!/usr/bin/env python3
# Copyright (c) 2024-2026 Jesse Morgan / Thornveil LLC
# SPDX-License-Identifier: LicenseRef-Proprietary

"""Generate synthetic tool-use training data for Claude Code tool calling.

Produces DPO preference pairs that teach Qwen3.5-122B to emit <tool_call> XML
for every Claude Code tool. Each pair has:
  - chosen: correct <tool_call> XML format
  - rejected: plausible but wrong text-only description of the action

Output: ~/.rigrun/training/tool-training-data.jsonl
Format matches build_dpo_dataset.py expectations (prompt, chosen, rejected).

Usage:
    /opt/rigrun-venv/bin/python3 /opt/rigrun/scripts/generate_tool_training.py
"""

import json
import os
import random
import hashlib
from datetime import datetime, timezone

OUTPUT_PATH = os.path.expanduser("~/.rigrun/training/tool-training-data.jsonl")

# Seed for reproducibility
random.seed(42)

# ---------------------------------------------------------------------------
# System prompt used for all tool-use training
# ---------------------------------------------------------------------------
SYSTEM_PROMPT = (
    "You are a coding assistant with access to tools. When the user asks you "
    "to perform an action, you MUST use the appropriate tool rather than "
    "describing what you would do. Available tools: Read, Write, Edit, Bash, "
    "Glob, Grep, Agent, TaskCreate, NotebookEdit, WebSearch, WebFetch."
)

# ---------------------------------------------------------------------------
# Tool definitions with schemas and seed examples
# ---------------------------------------------------------------------------
TOOLS = {
    "Read": {
        "description": "Read a file from the filesystem",
        "params": {
            "file_path": {"type": "string", "description": "Absolute or relative path to the file"},
        },
        "optional_params": {
            "offset": {"type": "integer", "description": "Line number to start reading from"},
            "limit": {"type": "integer", "description": "Number of lines to read"},
        },
        "required": ["file_path"],
        "examples": [
            {"prompt": "Show me the contents of main.py", "input": {"file_path": "main.py"}},
            {"prompt": "Read the config file at /etc/nginx/nginx.conf", "input": {"file_path": "/etc/nginx/nginx.conf"}},
            {"prompt": "What's in package.json?", "input": {"file_path": "package.json"}},
            {"prompt": "Let me see the Dockerfile", "input": {"file_path": "Dockerfile"}},
            {"prompt": "Show me the README", "input": {"file_path": "README.md"}},
            {"prompt": "Open requirements.txt", "input": {"file_path": "requirements.txt"}},
            {"prompt": "Can you display the .env.example file?", "input": {"file_path": ".env.example"}},
            {"prompt": "Show me the Makefile", "input": {"file_path": "Makefile"}},
            {"prompt": "What does tsconfig.json contain?", "input": {"file_path": "tsconfig.json"}},
            {"prompt": "Read the first 20 lines of app.py", "input": {"file_path": "app.py", "limit": 20}},
        ],
    },
    "Write": {
        "description": "Write content to a file (creates or overwrites)",
        "params": {
            "file_path": {"type": "string", "description": "Path to the file to write"},
            "content": {"type": "string", "description": "The content to write"},
        },
        "optional_params": {},
        "required": ["file_path", "content"],
        "examples": [
            {
                "prompt": "Create a hello world Python script",
                "input": {"file_path": "hello.py", "content": "#!/usr/bin/env python3\nprint('Hello, World!')\n"},
            },
            {
                "prompt": "Write a .gitignore for a Node project",
                "input": {"file_path": ".gitignore", "content": "node_modules/\n.env\ndist/\ncoverage/\n*.log\n"},
            },
            {
                "prompt": "Create a basic Dockerfile for a Python Flask app",
                "input": {
                    "file_path": "Dockerfile",
                    "content": "FROM python:3.12-slim\nWORKDIR /app\nCOPY requirements.txt .\nRUN pip install --no-cache-dir -r requirements.txt\nCOPY . .\nEXPOSE 5000\nCMD [\"python\", \"app.py\"]\n",
                },
            },
            {
                "prompt": "Create a requirements.txt with flask and requests",
                "input": {"file_path": "requirements.txt", "content": "flask==3.1.0\nrequests==2.32.3\n"},
            },
            {
                "prompt": "Write a basic docker-compose.yml with a web service",
                "input": {
                    "file_path": "docker-compose.yml",
                    "content": "version: '3.8'\nservices:\n  web:\n    build: .\n    ports:\n      - '8080:5000'\n    environment:\n      - FLASK_ENV=development\n",
                },
            },
            {
                "prompt": "Create a conftest.py for pytest",
                "input": {
                    "file_path": "conftest.py",
                    "content": "import pytest\n\n\n@pytest.fixture\ndef app():\n    \"\"\"Create application for testing.\"\"\"\n    from app import create_app\n    app = create_app(testing=True)\n    yield app\n\n\n@pytest.fixture\ndef client(app):\n    \"\"\"Create test client.\"\"\"\n    return app.test_client()\n",
                },
            },
            {
                "prompt": "Write an empty __init__.py",
                "input": {"file_path": "src/__init__.py", "content": ""},
            },
            {
                "prompt": "Create a simple bash script to deploy",
                "input": {
                    "file_path": "deploy.sh",
                    "content": "#!/bin/bash\nset -euo pipefail\n\necho 'Building...'\ndocker build -t myapp .\n\necho 'Deploying...'\ndocker compose up -d\n\necho 'Done!'\n",
                },
            },
        ],
    },
    "Edit": {
        "description": "Edit a file by replacing an exact string match",
        "params": {
            "file_path": {"type": "string", "description": "Path to the file to edit"},
            "old_string": {"type": "string", "description": "The exact text to find and replace"},
            "new_string": {"type": "string", "description": "The replacement text"},
        },
        "optional_params": {
            "replace_all": {"type": "boolean", "description": "Replace all occurrences (default false)"},
        },
        "required": ["file_path", "old_string", "new_string"],
        "examples": [
            {
                "prompt": "Fix the typo in main.py, change 'pritn' to 'print'",
                "input": {"file_path": "main.py", "old_string": "pritn", "new_string": "print"},
            },
            {
                "prompt": "Change the port from 3000 to 8080 in server.js",
                "input": {"file_path": "server.js", "old_string": "port: 3000", "new_string": "port: 8080"},
            },
            {
                "prompt": "Update the version in package.json from 1.0.0 to 1.1.0",
                "input": {"file_path": "package.json", "old_string": "\"version\": \"1.0.0\"", "new_string": "\"version\": \"1.1.0\""},
            },
            {
                "prompt": "Replace the deprecated assertEquals with assertEqual in test_app.py",
                "input": {"file_path": "test_app.py", "old_string": "assertEquals", "new_string": "assertEqual", "replace_all": True},
            },
            {
                "prompt": "Add a new import for os at the top of utils.py after the sys import",
                "input": {"file_path": "utils.py", "old_string": "import sys", "new_string": "import sys\nimport os"},
            },
            {
                "prompt": "Change the database URL in config.py to use localhost",
                "input": {
                    "file_path": "config.py",
                    "old_string": "DATABASE_URL = \"postgres://prod-server:5432/mydb\"",
                    "new_string": "DATABASE_URL = \"postgres://localhost:5432/mydb\"",
                },
            },
            {
                "prompt": "Rename the function 'getData' to 'fetchData' in api.js",
                "input": {"file_path": "api.js", "old_string": "function getData(", "new_string": "function fetchData("},
            },
            {
                "prompt": "Fix the indentation bug -- the return statement should be inside the if block",
                "input": {
                    "file_path": "handler.py",
                    "old_string": "    if result:\n        process(result)\nreturn result",
                    "new_string": "    if result:\n        process(result)\n        return result",
                },
            },
        ],
    },
    "Bash": {
        "description": "Run a shell command and return its output",
        "params": {
            "command": {"type": "string", "description": "The shell command to execute"},
        },
        "optional_params": {
            "timeout": {"type": "integer", "description": "Optional timeout in milliseconds"},
            "run_in_background": {"type": "boolean", "description": "Run in background"},
            "description": {"type": "string", "description": "Description of the command"},
        },
        "required": ["command"],
        "examples": [
            {"prompt": "List all files in the current directory", "input": {"command": "ls -la"}},
            {"prompt": "Run the tests", "input": {"command": "npm test"}},
            {"prompt": "Check git status", "input": {"command": "git status"}},
            {"prompt": "Install dependencies", "input": {"command": "npm install"}},
            {"prompt": "Build the project", "input": {"command": "go build ./..."}},
            {"prompt": "Find all TODO comments in Python files", "input": {"command": "grep -rn 'TODO' --include='*.py' ."}},
            {"prompt": "Show me the disk usage", "input": {"command": "df -h"}},
            {"prompt": "What processes are using port 8080?", "input": {"command": "lsof -i :8080"}},
            {"prompt": "Create a new directory called 'tests'", "input": {"command": "mkdir -p tests"}},
            {"prompt": "Check if redis is running", "input": {"command": "systemctl status redis"}},
            {"prompt": "Run the Python linter", "input": {"command": "ruff check ."}},
            {"prompt": "Show the git log for the last 5 commits", "input": {"command": "git log --oneline -5"}},
            {"prompt": "Kill the process on port 3000", "input": {"command": "kill $(lsof -t -i:3000)"}},
            {"prompt": "Run the database migrations", "input": {"command": "python manage.py migrate"}},
            {"prompt": "Check Python version", "input": {"command": "python3 --version"}},
            {"prompt": "Compile the TypeScript project", "input": {"command": "npx tsc --noEmit"}},
            {"prompt": "Start the dev server", "input": {"command": "npm run dev"}},
            {"prompt": "Show current branch name", "input": {"command": "git branch --show-current"}},
            {"prompt": "Run cargo clippy on the Rust project", "input": {"command": "cargo clippy -- -D warnings"}},
            {"prompt": "Check for outdated npm packages", "input": {"command": "npm outdated"}},
        ],
    },
    "Glob": {
        "description": "Find files matching a glob pattern",
        "params": {
            "pattern": {"type": "string", "description": "Glob pattern to match files"},
        },
        "optional_params": {
            "path": {"type": "string", "description": "Directory to search in"},
        },
        "required": ["pattern"],
        "examples": [
            {"prompt": "Find all Python files", "input": {"pattern": "**/*.py"}},
            {"prompt": "Find all test files", "input": {"pattern": "**/test_*.py"}},
            {"prompt": "Find all TypeScript components", "input": {"pattern": "src/components/**/*.tsx"}},
            {"prompt": "Find all YAML configuration files", "input": {"pattern": "**/*.{yml,yaml}"}},
            {"prompt": "Find all Markdown files", "input": {"pattern": "**/*.md"}},
            {"prompt": "Find all Go files in the cmd directory", "input": {"pattern": "cmd/**/*.go"}},
            {"prompt": "Find all CSS files", "input": {"pattern": "**/*.css"}},
            {"prompt": "Find all migration files", "input": {"pattern": "**/migrations/*.sql"}},
            {"prompt": "Find all Rust source files", "input": {"pattern": "src/**/*.rs"}},
            {"prompt": "Find all shell scripts", "input": {"pattern": "**/*.sh"}},
            {"prompt": "Find all HTML templates", "input": {"pattern": "templates/**/*.html"}},
            {"prompt": "What JSON files are in the project?", "input": {"pattern": "**/*.json"}},
        ],
    },
    "Grep": {
        "description": "Search file contents using regex",
        "params": {
            "pattern": {"type": "string", "description": "Regex pattern to search for"},
        },
        "optional_params": {
            "path": {"type": "string", "description": "File or directory to search in"},
            "glob": {"type": "string", "description": "Glob pattern to filter files"},
            "output_mode": {"type": "string", "description": "content, files_with_matches, or count"},
            "-i": {"type": "boolean", "description": "Case insensitive search"},
            "-C": {"type": "integer", "description": "Context lines around match"},
            "type": {"type": "string", "description": "File type filter (e.g. py, js, rust)"},
        },
        "required": ["pattern"],
        "examples": [
            {"prompt": "Find where the login function is defined", "input": {"pattern": "def login", "path": "."}},
            {"prompt": "Search for API endpoints in the source", "input": {"pattern": "app\\.(get|post|put|delete)", "path": "src/"}},
            {"prompt": "Find all imports of React", "input": {"pattern": "import.*React", "path": "src/"}},
            {"prompt": "Find all TODO and FIXME comments", "input": {"pattern": "(TODO|FIXME)", "path": "."}},
            {"prompt": "Search for uses of the deprecated API", "input": {"pattern": "oldApiCall\\(", "path": ".", "output_mode": "files_with_matches"}},
            {"prompt": "How many times is the logger used?", "input": {"pattern": "logger\\.", "path": "src/", "output_mode": "count"}},
            {"prompt": "Find where DATABASE_URL is set", "input": {"pattern": "DATABASE_URL", "path": "."}},
            {"prompt": "Search for class definitions in Python files", "input": {"pattern": "^class \\w+", "type": "py"}},
            {"prompt": "Find error handling patterns in Go", "input": {"pattern": "if err != nil", "type": "go"}},
            {"prompt": "Find all async functions in TypeScript", "input": {"pattern": "async\\s+function", "type": "ts"}},
            {"prompt": "Search for password in config files, case insensitive", "input": {"pattern": "password", "-i": True, "glob": "*.{yml,yaml,toml,ini,cfg}"}},
            {"prompt": "Find where the User model is defined", "input": {"pattern": "class User", "path": "."}},
        ],
    },
    "Agent": {
        "description": "Launch a sub-agent to handle complex multi-step tasks",
        "params": {
            "prompt": {"type": "string", "description": "Instructions for the sub-agent"},
            "description": {"type": "string", "description": "Short description of the task"},
        },
        "optional_params": {},
        "required": ["prompt", "description"],
        "examples": [
            {
                "prompt": "Research how authentication works in this codebase",
                "input": {
                    "prompt": "Explore the codebase and find all authentication-related files, middleware, and patterns. Look at login flows, token handling, session management, and any auth middleware. Report what you find with file paths and key patterns.",
                    "description": "Research authentication patterns in the codebase",
                },
            },
            {
                "prompt": "Do a comprehensive security audit of this Express app",
                "input": {
                    "prompt": "Review the Express application for common security vulnerabilities: SQL injection, XSS, CSRF, insecure headers, missing rate limiting, exposed secrets, and unsafe dependencies. Check middleware, route handlers, and database queries.",
                    "description": "Security audit of Express application",
                },
            },
            {
                "prompt": "Figure out how the deployment pipeline works",
                "input": {
                    "prompt": "Investigate the CI/CD pipeline by examining Dockerfiles, GitHub Actions workflows, Makefiles, deploy scripts, and any infrastructure-as-code files. Map out the full deployment flow from commit to production.",
                    "description": "Map deployment pipeline",
                },
            },
            {
                "prompt": "Analyze the database schema and find potential issues",
                "input": {
                    "prompt": "Examine all migration files, model definitions, and schema files. Identify missing indexes, potential N+1 queries, denormalization issues, and suggest improvements.",
                    "description": "Database schema analysis",
                },
            },
        ],
    },
    "TaskCreate": {
        "description": "Create a task to track work progress",
        "params": {
            "subject": {"type": "string", "description": "Task title"},
            "description": {"type": "string", "description": "Task description"},
        },
        "optional_params": {},
        "required": ["subject", "description"],
        "examples": [
            {
                "prompt": "Create a task list for refactoring the auth module",
                "input": {
                    "subject": "Refactor auth module",
                    "description": "Break auth.py into: login.py, registration.py, middleware.py, and tokens.py. Update all imports and add tests for each.",
                },
            },
            {
                "prompt": "Track the work needed to upgrade to Python 3.13",
                "input": {
                    "subject": "Upgrade to Python 3.13",
                    "description": "Update pyproject.toml, fix deprecated syntax, test all modules, update CI matrix, and verify Docker base images.",
                },
            },
            {
                "prompt": "Make a task for fixing the flaky tests",
                "input": {
                    "subject": "Fix flaky tests in CI",
                    "description": "Identify and fix intermittent test failures: test_concurrent_writes, test_websocket_reconnect, test_cache_invalidation. Root cause analysis and fixes for each.",
                },
            },
            {
                "prompt": "Create a task for the API pagination feature",
                "input": {
                    "subject": "Add cursor-based pagination to REST API",
                    "description": "Implement cursor-based pagination for all list endpoints. Add cursor encoding/decoding, update serializers, add pagination headers, and write integration tests.",
                },
            },
        ],
    },
    "NotebookEdit": {
        "description": "Edit a cell in a Jupyter notebook",
        "params": {
            "file_path": {"type": "string", "description": "Path to the .ipynb file"},
            "cell_number": {"type": "integer", "description": "Cell index to edit (0-based)"},
            "new_source": {"type": "string", "description": "New source code for the cell"},
        },
        "optional_params": {},
        "required": ["file_path", "cell_number", "new_source"],
        "examples": [
            {
                "prompt": "Update cell 3 in the analysis notebook to use pandas",
                "input": {
                    "file_path": "analysis.ipynb",
                    "cell_number": 3,
                    "new_source": "import pandas as pd\n\ndf = pd.read_csv('data.csv')\ndf.head()",
                },
            },
            {
                "prompt": "Fix the import cell in the ML notebook",
                "input": {
                    "file_path": "ml_pipeline.ipynb",
                    "cell_number": 0,
                    "new_source": "import numpy as np\nimport pandas as pd\nimport matplotlib.pyplot as plt\nfrom sklearn.model_selection import train_test_split\nfrom sklearn.ensemble import RandomForestClassifier\n\n%matplotlib inline",
                },
            },
            {
                "prompt": "Update the visualization cell to use a bar chart instead",
                "input": {
                    "file_path": "report.ipynb",
                    "cell_number": 5,
                    "new_source": "fig, ax = plt.subplots(figsize=(10, 6))\nax.bar(df['category'], df['count'], color='steelblue')\nax.set_xlabel('Category')\nax.set_ylabel('Count')\nax.set_title('Distribution by Category')\nplt.xticks(rotation=45)\nplt.tight_layout()\nplt.show()",
                },
            },
            {
                "prompt": "Replace cell 2 in the ETL notebook with the corrected SQL query",
                "input": {
                    "file_path": "etl.ipynb",
                    "cell_number": 2,
                    "new_source": "query = \"\"\"\nSELECT u.id, u.name, COUNT(o.id) as order_count\nFROM users u\nLEFT JOIN orders o ON u.id = o.user_id\nWHERE o.created_at >= '2025-01-01'\nGROUP BY u.id, u.name\nORDER BY order_count DESC\nLIMIT 100\n\"\"\"\ndf = pd.read_sql(query, engine)",
                },
            },
        ],
    },
    "WebSearch": {
        "description": "Search the web for information",
        "params": {
            "query": {"type": "string", "description": "Search query"},
        },
        "optional_params": {},
        "required": ["query"],
        "examples": [
            {"prompt": "Look up the latest React hooks documentation", "input": {"query": "React hooks useEffect documentation 2026"}},
            {"prompt": "Search for Go error handling best practices", "input": {"query": "Go error handling best practices wrapping errors"}},
            {"prompt": "How do I use Python's match statement?", "input": {"query": "Python 3.10 structural pattern matching match case syntax"}},
            {"prompt": "What's the current LTS version of Node.js?", "input": {"query": "Node.js current LTS version 2026"}},
            {"prompt": "Find documentation on Kubernetes horizontal pod autoscaler", "input": {"query": "Kubernetes HPA horizontal pod autoscaler configuration guide"}},
            {"prompt": "Search for the FastAPI middleware docs", "input": {"query": "FastAPI middleware CORS authentication documentation"}},
            {"prompt": "What are the breaking changes in Rust 2024 edition?", "input": {"query": "Rust 2024 edition breaking changes migration guide"}},
            {"prompt": "How do I set up GitHub Actions for a monorepo?", "input": {"query": "GitHub Actions monorepo CI workflow path filtering"}},
        ],
    },
    "WebFetch": {
        "description": "Fetch content from a URL",
        "params": {
            "url": {"type": "string", "description": "The URL to fetch"},
        },
        "optional_params": {},
        "required": ["url"],
        "examples": [
            {
                "prompt": "Fetch the README from that GitHub repo",
                "input": {"url": "https://raw.githubusercontent.com/user/repo/main/README.md"},
            },
            {
                "prompt": "Get the content of this API documentation page",
                "input": {"url": "https://docs.example.com/api/v2/reference"},
            },
            {
                "prompt": "Download the JSON schema from that URL",
                "input": {"url": "https://json-schema.org/draft/2020-12/schema"},
            },
            {
                "prompt": "Check what's at this endpoint",
                "input": {"url": "https://api.github.com/repos/facebook/react/releases/latest"},
            },
            {
                "prompt": "Fetch the OpenAPI spec",
                "input": {"url": "https://petstore.swagger.io/v2/swagger.json"},
            },
        ],
    },
}

# ---------------------------------------------------------------------------
# Variation templates -- used to generate many more examples per tool
# ---------------------------------------------------------------------------
READ_VARIATIONS = [
    ("What does {f} look like?", "{f}"),
    ("Can you read {f} for me?", "{f}"),
    ("I need to see the contents of {f}", "{f}"),
    ("Open {f} and show me what's inside", "{f}"),
    ("Display {f}", "{f}"),
    ("Show {f}", "{f}"),
    ("Pull up {f}", "{f}"),
    ("Look at {f}", "{f}"),
    ("Check {f} for me", "{f}"),
    ("What's in {f} right now?", "{f}"),
]

READ_FILES = [
    "main.py", "app.py", "index.js", "server.ts", "go.mod", "Cargo.toml",
    "pyproject.toml", "setup.cfg", "webpack.config.js", "vite.config.ts",
    ".eslintrc.json", ".prettierrc", "jest.config.js", "tailwind.config.js",
    "docker-compose.yml", "nginx.conf", "supervisord.conf", "gunicorn.conf.py",
    "alembic.ini", "babel.config.js", "rollup.config.mjs", "turbo.json",
    "/etc/hosts", "/proc/cpuinfo", "~/.bashrc", "~/.ssh/config",
    "src/App.tsx", "src/main.rs", "cmd/server/main.go", "lib/utils.rb",
    "Gemfile", "Cargo.lock", "poetry.lock", "pnpm-lock.yaml",
]

BASH_VARIATIONS = [
    ("Run {cmd}", "{cmd}"),
    ("Execute {cmd}", "{cmd}"),
    ("Can you run {cmd}?", "{cmd}"),
    ("Please execute: {cmd}", "{cmd}"),
    ("I need you to run {cmd}", "{cmd}"),
]

BASH_COMMANDS = [
    "ls -la", "git status", "git diff", "git log --oneline -10",
    "npm test", "npm run build", "npm run lint", "npm start",
    "pytest -v", "python -m pytest tests/", "ruff check .", "mypy .",
    "go test ./...", "go vet ./...", "cargo test", "cargo build --release",
    "docker ps", "docker compose up -d", "docker logs web",
    "curl -s http://localhost:3000/health", "ping -c 3 google.com",
    "cat /proc/meminfo | head -5", "free -h", "uptime", "whoami",
    "pip install -e .", "pip freeze", "conda list",
    "find . -name '*.pyc' -delete", "du -sh node_modules/",
    "tar -czf backup.tar.gz src/", "wc -l src/**/*.py",
    "git stash", "git stash pop", "git checkout -b feature/new-api",
    "make clean && make build", "cmake --build build/",
    "systemctl status nginx", "journalctl -u myapp -f --no-pager -n 50",
    "psql -c 'SELECT count(*) FROM users;'",
    "redis-cli ping", "mongosh --eval 'db.stats()'",
]

GLOB_VARIATIONS = [
    ("Find all {desc} files", "{pat}"),
    ("Show me every {desc} file in the project", "{pat}"),
    ("List the {desc} files", "{pat}"),
    ("What {desc} files exist?", "{pat}"),
    ("Search for {desc} files", "{pat}"),
]

GLOB_PATTERNS = [
    ("Python", "**/*.py"), ("JavaScript", "**/*.js"), ("TypeScript", "**/*.ts"),
    ("React component", "**/*.tsx"), ("Vue", "**/*.vue"), ("Svelte", "**/*.svelte"),
    ("CSS", "**/*.css"), ("SCSS", "**/*.scss"), ("HTML", "**/*.html"),
    ("Go", "**/*.go"), ("Rust", "**/*.rs"), ("Java", "**/*.java"),
    ("Kotlin", "**/*.kt"), ("Swift", "**/*.swift"), ("C++", "**/*.cpp"),
    ("Ruby", "**/*.rb"), ("PHP", "**/*.php"), ("Lua", "**/*.lua"),
    ("SQL", "**/*.sql"), ("proto", "**/*.proto"), ("GraphQL", "**/*.graphql"),
    ("TOML config", "**/*.toml"), ("YAML config", "**/*.{yml,yaml}"),
    ("JSON config", "**/*.json"), ("XML", "**/*.xml"),
    ("Dockerfile", "**/Dockerfile*"), ("Makefile", "**/Makefile"),
    ("shell script", "**/*.sh"), ("test", "**/test_*.py"),
    ("migration", "**/migrations/**/*.py"), ("fixture", "**/fixtures/**/*.json"),
]

GREP_VARIATIONS = [
    ("Search for {desc}", "{pat}"),
    ("Find {desc}", "{pat}"),
    ("Where is {desc}?", "{pat}"),
    ("Look for {desc} in the code", "{pat}"),
    ("Grep for {desc}", "{pat}"),
]

GREP_PATTERNS = [
    ("the main function", "def main\\(|func main\\(|int main\\("),
    ("environment variable usage", "os\\.environ|process\\.env|std::env"),
    ("HTTP status codes", "status[_ ]?code.*[45]\\d\\d"),
    ("print statements", "print\\(|console\\.log\\(|fmt\\.Print"),
    ("exception handling", "except\\s+\\w+|catch\\s*\\("),
    ("database connections", "connect\\(|create_engine\\(|ConnectionPool"),
    ("file I/O operations", "open\\(.*['\"]r|readFile|WriteFile"),
    ("regular expression usage", "re\\.(compile|match|search)|RegExp\\("),
    ("authentication checks", "(is_authenticated|requireAuth|@login_required)"),
    ("API versioning", "/api/v[0-9]+/"),
    ("hardcoded URLs", "https?://[a-zA-Z0-9]"),
    ("magic numbers", "(?<!\\w)\\d{3,}(?!\\w)"),
    ("type annotations", "def \\w+\\(.*:.*\\) ->"),
    ("deprecated decorators", "@deprecated|@obsolete"),
    ("SQL queries", "SELECT.*FROM|INSERT INTO|UPDATE.*SET"),
]

EDIT_VARIATIONS = [
    ("In {f}, change '{old}' to '{new}'", {"file_path": "{f}", "old_string": "{old}", "new_string": "{new}"}),
    ("Update {f}: replace '{old}' with '{new}'", {"file_path": "{f}", "old_string": "{old}", "new_string": "{new}"}),
    ("Fix {f} by changing '{old}' to '{new}'", {"file_path": "{f}", "old_string": "{old}", "new_string": "{new}"}),
]

EDIT_REPLACEMENTS = [
    ("app.py", "DEBUG = True", "DEBUG = False"),
    ("config.py", "localhost", "0.0.0.0"),
    ("settings.py", "ALLOWED_HOSTS = []", "ALLOWED_HOSTS = [\"*\"]"),
    ("index.js", "const port = 3000", "const port = process.env.PORT || 3000"),
    ("main.go", "log.Fatal(\"error\")", "log.Fatalf(\"error: %v\", err)"),
    ("Makefile", "go build", "go build -ldflags '-s -w'"),
    ("package.json", "\"node\": \">=16\"", "\"node\": \">=20\""),
    ("tsconfig.json", "\"target\": \"es2020\"", "\"target\": \"es2022\""),
    (".github/workflows/ci.yml", "runs-on: ubuntu-20.04", "runs-on: ubuntu-24.04"),
    ("README.md", "v1.0", "v2.0"),
]

# ---------------------------------------------------------------------------
# Rejected response templates
# ---------------------------------------------------------------------------
REJECTED_TEMPLATES = {
    "Read": [
        "I would read the file {file_path} to see its contents. Let me describe what I'd expect to find there.",
        "To view {file_path}, I would use a file reading operation. The file likely contains configuration or source code.",
        "I'll look at {file_path} for you. Based on the file extension, it's likely a {ext} file that contains project settings or code.",
        "Let me check {file_path}. I'd open it and display the contents. Without reading it yet, I can tell you it's a {ext} file.",
        "Sure, I can help with that. The file {file_path} should be readable. I would open it and show you what's inside.",
    ],
    "Write": [
        "I would create {file_path} with the appropriate content for your needs. Here's what I'd put in it:\n\n```\n{summary}\n```\n\nWould you like me to proceed?",
        "To create {file_path}, I would write a file containing {summary}. Let me know if you'd like me to go ahead.",
        "I can help with that. I would write a new file at {file_path} with content suitable for {summary}.",
    ],
    "Edit": [
        "I would edit {file_path} by finding '{old_string}' and replacing it with '{new_string}'. This should fix the issue you mentioned.",
        "To make that change in {file_path}, I'd locate the text '{old_string}' and update it to '{new_string}'. Shall I proceed?",
        "In {file_path}, I would find and replace '{old_string}' with '{new_string}'. This is a straightforward text substitution.",
    ],
    "Bash": [
        "I would run the command `{command}` to accomplish this. The expected output would show you the relevant information.",
        "To do that, I'd execute `{command}` in the terminal. This command will {description}.",
        "I would use the shell command `{command}`. This should give you the information you're looking for.",
        "Running `{command}` would accomplish this task. It will {description}.",
    ],
    "Glob": [
        "I would search for files matching the pattern {pattern}. This would find all relevant files in the project.",
        "To find those files, I'd use the glob pattern {pattern}. This searches recursively through the directory tree.",
        "I'd look for files matching {pattern}. Based on typical project structures, you'd likely see several matches.",
    ],
    "Grep": [
        "I would search through the codebase for the pattern `{pattern}`. This regex would match relevant occurrences in your source files.",
        "To find that, I'd search for `{pattern}` across the project files. This should locate all relevant instances.",
        "I'd grep for `{pattern}` in the codebase. The results would show you where this pattern appears.",
    ],
    "Agent": [
        "I would investigate this by looking through multiple files and tracing the code paths. Let me describe my approach: {summary}",
        "To research this, I would systematically explore the codebase. Here's my plan: {summary}",
        "I'd approach this by examining the relevant files and patterns. My analysis strategy: {summary}",
    ],
    "TaskCreate": [
        "I would create a task to track this work. The task would cover: {summary}",
        "Let me outline what this task would include: {summary}. I'd track it with a descriptive title.",
        "I'd set up a task for this. It would include: {summary}",
    ],
    "NotebookEdit": [
        "I would update cell {cell_number} in {file_path} with the corrected code. The new code would include the necessary imports and logic.",
        "To fix that notebook cell, I'd replace the contents of cell {cell_number} in {file_path} with the updated code.",
        "I'd edit cell {cell_number} of the notebook at {file_path}. The corrected version would use the proper library calls.",
    ],
    "WebSearch": [
        "I would search the web for '{query}' to find the most current documentation and best practices.",
        "To answer that, I'd look up '{query}' online. Based on my knowledge, here's what I can share already...",
        "I'd search for '{query}' to get the latest information. In the meantime, from what I know...",
    ],
    "WebFetch": [
        "I would fetch the content at {url} to retrieve the information you need.",
        "To get that content, I'd make a request to {url} and display the results.",
        "I'd retrieve the page at {url}. This should contain the information you're looking for.",
    ],
}

# ---------------------------------------------------------------------------
# Multi-tool sequence definitions
# ---------------------------------------------------------------------------
MULTI_TOOL_EXAMPLES = [
    {
        "prompt": "Read config.json and update the port to 8080",
        "tools": [
            ("Read", {"file_path": "config.json"}),
            ("Edit", {"file_path": "config.json", "old_string": "\"port\": 3000", "new_string": "\"port\": 8080"}),
        ],
        "rejected": "I would first read config.json to see the current port setting, then edit it to change the port to 8080. The file likely has a JSON structure with a port field that I'd update.",
    },
    {
        "prompt": "Find all Python files and check which ones import requests",
        "tools": [
            ("Glob", {"pattern": "**/*.py"}),
            ("Grep", {"pattern": "import requests|from requests", "type": "py"}),
        ],
        "rejected": "I would first find all Python files in the project using a glob search, then search through them for imports of the requests library. This two-step approach ensures I don't miss any files.",
    },
    {
        "prompt": "Check what branch we're on and show recent commits",
        "tools": [
            ("Bash", {"command": "git branch --show-current"}),
            ("Bash", {"command": "git log --oneline -10"}),
        ],
        "rejected": "I would check the current Git branch and then look at the recent commit history. The branch name tells you which feature or fix you're working on, and the log shows recent activity.",
    },
    {
        "prompt": "Create a new test file and run the tests",
        "tools": [
            ("Write", {"file_path": "tests/test_utils.py", "content": "import pytest\nfrom src.utils import helper\n\n\ndef test_helper_returns_string():\n    result = helper()\n    assert isinstance(result, str)\n\n\ndef test_helper_not_empty():\n    result = helper()\n    assert len(result) > 0\n"}),
            ("Bash", {"command": "pytest tests/test_utils.py -v"}),
        ],
        "rejected": "I would create a new test file at tests/test_utils.py with some basic test cases, then run pytest to verify they pass. The tests would cover basic functionality of the utils module.",
    },
    {
        "prompt": "Find all TODO comments and create a task to track them",
        "tools": [
            ("Grep", {"pattern": "TODO|FIXME|HACK", "path": "."}),
            ("TaskCreate", {"subject": "Address TODO/FIXME comments", "description": "Review and resolve all TODO, FIXME, and HACK comments found across the codebase. Prioritize by severity and impact."}),
        ],
        "rejected": "I would search the entire codebase for TODO, FIXME, and HACK comments, then create a tracking task so we can methodically address them. These comments usually indicate technical debt.",
    },
    {
        "prompt": "Read the Dockerfile and check if the base image is up to date",
        "tools": [
            ("Read", {"file_path": "Dockerfile"}),
            ("WebSearch", {"query": "latest Python Docker official image tag 2026"}),
        ],
        "rejected": "I would read the current Dockerfile to see which base image is being used, then search online to check if there's a newer version available. Keeping base images updated is important for security.",
    },
    {
        "prompt": "Show me the package.json and install the missing dependencies",
        "tools": [
            ("Read", {"file_path": "package.json"}),
            ("Bash", {"command": "npm install"}),
        ],
        "rejected": "I would first look at package.json to understand what dependencies are declared, then run npm install to ensure all of them are properly installed in node_modules.",
    },
    {
        "prompt": "Find all route definitions and search for any that are missing authentication",
        "tools": [
            ("Grep", {"pattern": "app\\.(get|post|put|delete|patch)\\(", "path": "src/routes/"}),
            ("Grep", {"pattern": "app\\.(get|post|put|delete|patch)\\([^)]*(?!auth)", "path": "src/routes/"}),
        ],
        "rejected": "I would search for all route definitions in the routes directory, then cross-reference them to find any that don't have authentication middleware applied. Unauthenticated routes could be a security risk.",
    },
    {
        "prompt": "Check the disk space and clean up docker artifacts",
        "tools": [
            ("Bash", {"command": "df -h"}),
            ("Bash", {"command": "docker system prune -f"}),
        ],
        "rejected": "I would check the current disk usage with df, then clean up unused Docker images, containers, and build cache with docker system prune to free up space.",
    },
    {
        "prompt": "Look up the FastAPI WebSocket docs and create a basic WebSocket endpoint",
        "tools": [
            ("WebSearch", {"query": "FastAPI WebSocket endpoint documentation 2026"}),
            ("Write", {
                "file_path": "ws.py",
                "content": "from fastapi import FastAPI, WebSocket\n\napp = FastAPI()\n\n\n@app.websocket('/ws')\nasync def websocket_endpoint(websocket: WebSocket):\n    await websocket.accept()\n    while True:\n        data = await websocket.receive_text()\n        await websocket.send_text(f'Echo: {data}')\n",
            }),
        ],
        "rejected": "I would search for the FastAPI WebSocket documentation to understand the current API, then create a basic WebSocket endpoint file. WebSocket support in FastAPI is built on Starlette's WebSocket handling.",
    },
    {
        "prompt": "Read the migration file and run the database migration",
        "tools": [
            ("Read", {"file_path": "migrations/versions/001_add_users_table.py"}),
            ("Bash", {"command": "alembic upgrade head"}),
        ],
        "rejected": "I would first review the migration file to understand what schema changes it makes, then run the Alembic migration to apply those changes to the database.",
    },
    {
        "prompt": "Find all configuration files and check for hardcoded secrets",
        "tools": [
            ("Glob", {"pattern": "**/*.{yml,yaml,toml,ini,cfg,json,env}"}),
            ("Grep", {"pattern": "(password|secret|api_key|token)\\s*[:=]\\s*['\"][^'\"]+['\"]", "-i": True, "path": "."}),
        ],
        "rejected": "I would search for all configuration files in the project, then scan them for any hardcoded passwords, secrets, or API keys. Hardcoded credentials are a common security vulnerability.",
    },
    {
        "prompt": "Update the notebook imports and run the data pipeline",
        "tools": [
            ("NotebookEdit", {"file_path": "pipeline.ipynb", "cell_number": 0, "new_source": "import pandas as pd\nimport numpy as np\nfrom pathlib import Path\nimport logging\n\nlogging.basicConfig(level=logging.INFO)"}),
            ("Bash", {"command": "jupyter nbconvert --execute pipeline.ipynb --to notebook --inplace"}),
        ],
        "rejected": "I would update the import cell in the Jupyter notebook to include all necessary dependencies, then execute the notebook using nbconvert. This ensures the pipeline runs end-to-end with the correct imports.",
    },
    {
        "prompt": "Search for the error message online and fix the bug",
        "tools": [
            ("WebSearch", {"query": "TypeError: cannot unpack non-iterable NoneType object Python fix"}),
            ("Edit", {"file_path": "handler.py", "old_string": "result = process(data)", "new_string": "result = process(data)\nif result is None:\n    result = (None, None)"}),
        ],
        "rejected": "I would look up the TypeError about unpacking NoneType to understand common causes, then apply a fix to handle the case where process() returns None instead of a tuple.",
    },
    {
        "prompt": "Read the CI config and add a linting step",
        "tools": [
            ("Read", {"file_path": ".github/workflows/ci.yml"}),
            ("Edit", {
                "file_path": ".github/workflows/ci.yml",
                "old_string": "      - name: Run tests\n        run: pytest",
                "new_string": "      - name: Lint\n        run: ruff check .\n\n      - name: Run tests\n        run: pytest",
            }),
        ],
        "rejected": "I would review the current CI configuration, then add a linting step before the test step. Running linters in CI catches code quality issues early in the development process.",
    },
    {
        "prompt": "Check the logs for errors and restart the service",
        "tools": [
            ("Bash", {"command": "journalctl -u myapp --since '1 hour ago' --no-pager | grep -i error | tail -20"}),
            ("Bash", {"command": "sudo systemctl restart myapp"}),
        ],
        "rejected": "I would check the system logs for recent errors from the application service, then restart it. Reviewing logs first helps understand why the service might be failing before restarting.",
    },
    {
        "prompt": "Find all test files and run only the failing ones",
        "tools": [
            ("Glob", {"pattern": "**/test_*.py"}),
            ("Bash", {"command": "pytest --tb=short -x --lf"}),
        ],
        "rejected": "I would locate all test files in the project structure, then run pytest with the --last-failed flag to re-run only the tests that failed in the previous run. The -x flag stops at the first failure for faster feedback.",
    },
    {
        "prompt": "Fetch the API schema and generate TypeScript types",
        "tools": [
            ("WebFetch", {"url": "https://api.example.com/openapi.json"}),
            ("Bash", {"command": "npx openapi-typescript https://api.example.com/openapi.json -o src/api/types.ts"}),
        ],
        "rejected": "I would download the OpenAPI schema from the API endpoint, then use openapi-typescript to automatically generate TypeScript type definitions. This ensures our types stay in sync with the API.",
    },
    {
        "prompt": "Launch a deep investigation of the performance issues and create a task for the fixes",
        "tools": [
            ("Agent", {"prompt": "Profile the application for performance bottlenecks. Check: N+1 queries in ORM usage, unindexed database queries, synchronous I/O in async contexts, memory leaks from unclosed resources, and slow third-party API calls. Report findings with file paths and specific code locations.", "description": "Performance investigation"}),
            ("TaskCreate", {"subject": "Fix performance bottlenecks", "description": "Address performance issues identified during profiling: optimize database queries, add missing indexes, fix async patterns, and add caching for slow external calls."}),
        ],
        "rejected": "I would conduct a thorough investigation of the application's performance, looking at database queries, async patterns, memory usage, and external API calls. Then I'd create a task to track all the fixes needed. This kind of analysis requires examining many files across the codebase.",
    },
]

# ---------------------------------------------------------------------------
# Formatting helpers
# ---------------------------------------------------------------------------

def format_tool_call(tool_name: str, params: dict) -> str:
    """Format a tool call in Qwen3.5 native XML format.

    Produces:
        <tool_call>
        <function=ToolName>
        <parameter=param1>
        value1
        </parameter>
        </function>
        </tool_call>
    """
    lines = ["<tool_call>", f"<function={tool_name}>"]
    for key, value in params.items():
        # Convert non-string values to appropriate representations
        if isinstance(value, bool):
            str_val = "true" if value else "false"
        elif isinstance(value, (int, float)):
            str_val = str(value)
        else:
            str_val = str(value)
        lines.append(f"<parameter={key}>")
        lines.append(str_val)
        lines.append("</parameter>")
    lines.append("</function>")
    lines.append("</tool_call>")
    return "\n".join(lines)


def format_multi_tool_call(tool_calls: list[tuple[str, dict]]) -> str:
    """Format multiple sequential tool calls."""
    parts = []
    for tool_name, params in tool_calls:
        parts.append(format_tool_call(tool_name, params))
    return "\n\n".join(parts)


def format_prompt(user_message: str) -> str:
    """Format the prompt as a JSON-encoded message list (matching DPO pipeline)."""
    return json.dumps([
        {"role": "system", "content": SYSTEM_PROMPT},
        {"role": "user", "content": user_message},
    ])


def get_rejected_response(tool_name: str, params: dict) -> str:
    """Generate a plausible but incorrect text-only response."""
    templates = REJECTED_TEMPLATES.get(tool_name, [])
    if not templates:
        return f"I would use the {tool_name} tool to accomplish this task. Let me describe my approach..."

    template = random.choice(templates)

    # Build substitution dict
    subs = dict(params)
    # Convert all values to strings for safe formatting
    for k, v in subs.items():
        subs[k] = str(v)

    if "file_path" in subs:
        ext = os.path.splitext(subs["file_path"])[1] or "unknown"
        subs["ext"] = ext
    if "content" in subs:
        content_str = subs["content"]
        subs["summary"] = content_str[:80] + "..." if len(content_str) > 80 else content_str
    if "prompt" in subs and tool_name == "Agent":
        subs["summary"] = subs["prompt"][:100] + "..."
    if "subject" in subs:
        subs["summary"] = subs.get("description", subs["subject"])[:100]
    if "command" in subs:
        cmd = subs["command"]
        subs["description"] = f"execute '{cmd}' and show the output"

    # Safe format -- only substitute keys that exist in the template
    try:
        return template.format(**subs)
    except KeyError:
        return f"I would use the {tool_name} tool to accomplish this. Let me walk you through what I'd do..."


def make_pair(user_prompt: str, tool_name: str, params: dict) -> dict:
    """Create a single DPO preference pair."""
    return {
        "prompt": format_prompt(user_prompt),
        "chosen": format_tool_call(tool_name, params),
        "rejected": get_rejected_response(tool_name, params),
        "source": "synthetic-tool-training",
        "tool": tool_name,
    }


def make_multi_pair(user_prompt: str, tool_calls: list[tuple[str, dict]], rejected: str) -> dict:
    """Create a DPO preference pair for multi-tool sequences."""
    return {
        "prompt": format_prompt(user_prompt),
        "chosen": format_multi_tool_call(tool_calls),
        "rejected": rejected,
        "source": "synthetic-tool-training-multi",
        "tools": [t[0] for t in tool_calls],
    }


# ---------------------------------------------------------------------------
# Generation functions
# ---------------------------------------------------------------------------

def generate_seed_examples() -> list[dict]:
    """Generate pairs from the hand-written seed examples."""
    pairs = []
    for tool_name, tool_def in TOOLS.items():
        for ex in tool_def["examples"]:
            pairs.append(make_pair(ex["prompt"], tool_name, ex["input"]))
    return pairs


def generate_read_variations() -> list[dict]:
    """Generate Read tool variations from template x file combinations."""
    pairs = []
    for template, _ in READ_VARIATIONS:
        for f in random.sample(READ_FILES, min(6, len(READ_FILES))):
            prompt = template.format(f=f)
            pairs.append(make_pair(prompt, "Read", {"file_path": f}))
    return pairs


def generate_bash_variations() -> list[dict]:
    """Generate Bash tool variations."""
    pairs = []
    for template, _ in BASH_VARIATIONS:
        for cmd in random.sample(BASH_COMMANDS, min(8, len(BASH_COMMANDS))):
            prompt = template.format(cmd=cmd)
            pairs.append(make_pair(prompt, "Bash", {"command": cmd}))
    return pairs


def generate_glob_variations() -> list[dict]:
    """Generate Glob tool variations."""
    pairs = []
    for template, _ in GLOB_VARIATIONS:
        for desc, pat in random.sample(GLOB_PATTERNS, min(8, len(GLOB_PATTERNS))):
            prompt = template.format(desc=desc)
            pairs.append(make_pair(prompt, "Glob", {"pattern": pat}))
    return pairs


def generate_grep_variations() -> list[dict]:
    """Generate Grep tool variations."""
    pairs = []
    for template, _ in GREP_VARIATIONS:
        for desc, pat in random.sample(GREP_PATTERNS, min(6, len(GREP_PATTERNS))):
            prompt = template.format(desc=desc)
            pairs.append(make_pair(prompt, "Grep", {"pattern": pat, "path": "."}))
    return pairs


def generate_edit_variations() -> list[dict]:
    """Generate Edit tool variations."""
    pairs = []
    for template, _ in EDIT_VARIATIONS:
        for f, old, new in EDIT_REPLACEMENTS:
            prompt = template.format(f=f, old=old, new=new)
            pairs.append(make_pair(prompt, "Edit", {
                "file_path": f, "old_string": old, "new_string": new
            }))
    return pairs


def generate_write_variations() -> list[dict]:
    """Generate additional Write tool examples."""
    templates = [
        ("Create a Python script that {desc}", "scripts/{name}.py", "{content}"),
        ("Write a configuration file for {desc}", "{name}", "{content}"),
    ]
    items = [
        {
            "desc": "prints the Fibonacci sequence up to n",
            "name": "fibonacci",
            "content": "#!/usr/bin/env python3\nimport sys\n\ndef fibonacci(n: int) -> list[int]:\n    seq = [0, 1]\n    while seq[-1] < n:\n        seq.append(seq[-1] + seq[-2])\n    return [x for x in seq if x <= n]\n\nif __name__ == '__main__':\n    n = int(sys.argv[1]) if len(sys.argv) > 1 else 100\n    print(fibonacci(n))\n",
        },
        {
            "desc": "reads a CSV and prints summary statistics",
            "name": "csv_summary",
            "content": "#!/usr/bin/env python3\nimport csv\nimport sys\nfrom collections import Counter\n\ndef summarize(path: str):\n    with open(path) as f:\n        reader = csv.DictReader(f)\n        rows = list(reader)\n    print(f'Rows: {len(rows)}')\n    print(f'Columns: {list(rows[0].keys()) if rows else []}')\n\nif __name__ == '__main__':\n    summarize(sys.argv[1])\n",
        },
        {
            "desc": "a Prettier config",
            "name": ".prettierrc",
            "content": "{\n  \"semi\": true,\n  \"trailingComma\": \"all\",\n  \"singleQuote\": true,\n  \"printWidth\": 100,\n  \"tabWidth\": 2\n}\n",
        },
        {
            "desc": "an ESLint config",
            "name": ".eslintrc.json",
            "content": "{\n  \"extends\": [\"eslint:recommended\", \"plugin:@typescript-eslint/recommended\"],\n  \"parser\": \"@typescript-eslint/parser\",\n  \"plugins\": [\"@typescript-eslint\"],\n  \"root\": true,\n  \"env\": {\"node\": true, \"es2022\": true}\n}\n",
        },
        {
            "desc": "a basic Makefile for a Go project",
            "name": "Makefile",
            "content": ".PHONY: build test lint clean\n\nbuild:\n\tgo build -o bin/app ./cmd/...\n\ntest:\n\tgo test -race -cover ./...\n\nlint:\n\tgolangci-lint run\n\nclean:\n\trm -rf bin/\n",
        },
        {
            "desc": "a systemd service unit file",
            "name": "myapp.service",
            "content": "[Unit]\nDescription=My Application\nAfter=network.target\n\n[Service]\nType=simple\nUser=app\nWorkingDirectory=/opt/myapp\nExecStart=/opt/myapp/bin/server\nRestart=always\nRestartSec=5\n\n[Install]\nWantedBy=multi-user.target\n",
        },
    ]

    pairs = []
    for template_prompt, template_path, _ in templates:
        for item in items:
            try:
                prompt = template_prompt.format(**item)
                fp = template_path.format(**item)
                pairs.append(make_pair(prompt, "Write", {
                    "file_path": fp, "content": item["content"]
                }))
            except (KeyError, IndexError):
                continue
    return pairs


def generate_websearch_variations() -> list[dict]:
    """Generate additional WebSearch variations."""
    queries = [
        ("How do I handle CORS in FastAPI?", "FastAPI CORS middleware configuration"),
        ("What's the best way to do database migrations in Django?", "Django database migrations best practices"),
        ("How to set up SSL with Let's Encrypt on Nginx?", "Let's Encrypt Nginx SSL certificate setup guide"),
        ("What are the new features in Python 3.13?", "Python 3.13 new features changelog"),
        ("How to implement rate limiting in Express?", "Express.js rate limiting middleware implementation"),
        ("Best practices for Docker multi-stage builds", "Docker multi-stage build best practices optimization"),
        ("How to use GitHub Actions matrix strategy?", "GitHub Actions matrix strategy multiple versions"),
        ("Kubernetes pod security standards explained", "Kubernetes pod security standards restricted baseline"),
        ("How to set up pre-commit hooks?", "pre-commit hooks Python setup configuration"),
        ("What is the difference between gRPC and REST?", "gRPC vs REST API comparison performance"),
    ]
    pairs = []
    for prompt, query in queries:
        pairs.append(make_pair(prompt, "WebSearch", {"query": query}))
    return pairs


def generate_webfetch_variations() -> list[dict]:
    """Generate additional WebFetch variations."""
    urls = [
        ("Fetch the latest release info for React", "https://api.github.com/repos/facebook/react/releases/latest"),
        ("Get the Python PEP 8 style guide", "https://peps.python.org/pep-0008/"),
        ("Download the Tailwind CSS config reference", "https://tailwindcss.com/docs/configuration"),
        ("Fetch the npm package info for express", "https://registry.npmjs.org/express/latest"),
        ("Get the Go standard library docs for net/http", "https://pkg.go.dev/net/http"),
        ("Fetch the Rust crate info for tokio", "https://crates.io/api/v1/crates/tokio"),
    ]
    pairs = []
    for prompt, url in urls:
        pairs.append(make_pair(prompt, "WebFetch", {"url": url}))
    return pairs


def generate_agent_variations() -> list[dict]:
    """Generate additional Agent variations."""
    tasks = [
        {
            "prompt": "Investigate why the tests are failing on CI but passing locally",
            "agent_prompt": "Compare the CI environment with local development. Check environment variables, dependency versions, database fixtures, and test isolation. Look at CI logs, Dockerfiles, and test configuration for discrepancies.",
            "description": "Debug CI test failures",
        },
        {
            "prompt": "Analyze the dependency tree and find any security vulnerabilities",
            "agent_prompt": "Examine package.json/requirements.txt/go.mod for direct and transitive dependencies. Check for known vulnerabilities, outdated packages, and unused dependencies. Run audit commands and analyze results.",
            "description": "Dependency security audit",
        },
        {
            "prompt": "Map out the entire API surface of this application",
            "agent_prompt": "Find all API endpoints, their HTTP methods, request/response schemas, authentication requirements, and rate limits. Check route files, controllers, middleware, and OpenAPI specs. Create a comprehensive API map.",
            "description": "API surface mapping",
        },
        {
            "prompt": "Review the error handling across the entire codebase",
            "agent_prompt": "Examine error handling patterns: are errors properly caught, logged, and propagated? Check for swallowed exceptions, missing error boundaries, inconsistent error formats, and proper HTTP status codes.",
            "description": "Error handling review",
        },
    ]
    pairs = []
    for task in tasks:
        pairs.append(make_pair(task["prompt"], "Agent", {
            "prompt": task["agent_prompt"],
            "description": task["description"],
        }))
    return pairs


def generate_taskcreate_variations() -> list[dict]:
    """Generate additional TaskCreate variations."""
    tasks = [
        ("Create a task for implementing user settings", "Implement user settings page", "Add a settings page with profile editing, notification preferences, theme selection, and account deletion. Include form validation and API integration."),
        ("Track the work to migrate from REST to GraphQL", "Migrate API from REST to GraphQL", "Implement GraphQL schema, resolvers, and dataloaders. Migrate endpoints incrementally, update client code, and maintain backwards compatibility during transition."),
        ("Make a task for the accessibility audit", "Accessibility (a11y) audit and fixes", "Run automated a11y scans, fix color contrast issues, add ARIA labels, ensure keyboard navigation, add screen reader support, and meet WCAG 2.1 AA compliance."),
        ("Create a task to improve the CI pipeline", "Optimize CI/CD pipeline", "Reduce build times by adding caching, parallelizing test runs, implementing incremental builds, and adding artifact caching. Target: under 5 minutes."),
        ("Track the logging infrastructure overhaul", "Structured logging overhaul", "Replace print/console.log with structured logging library. Add request tracing, log levels, JSON formatting, and integration with observability platform."),
    ]
    pairs = []
    for prompt, subject, description in tasks:
        pairs.append(make_pair(prompt, "TaskCreate", {
            "subject": subject,
            "description": description,
        }))
    return pairs


def generate_notebook_variations() -> list[dict]:
    """Generate additional NotebookEdit variations."""
    edits = [
        ("Fix the data loading cell in the analysis notebook", "analysis.ipynb", 1,
         "import pandas as pd\n\n# Load data with proper dtypes\ndf = pd.read_csv('data.csv', parse_dates=['created_at'], dtype={'id': int, 'status': 'category'})\nprint(f'Loaded {len(df)} rows, {len(df.columns)} columns')\ndf.info()"),
        ("Update the model training cell to use early stopping", "training.ipynb", 4,
         "from sklearn.ensemble import GradientBoostingClassifier\nfrom sklearn.model_selection import cross_val_score\n\nmodel = GradientBoostingClassifier(\n    n_estimators=500,\n    learning_rate=0.01,\n    max_depth=5,\n    validation_fraction=0.1,\n    n_iter_no_change=20,\n    random_state=42\n)\nscores = cross_val_score(model, X_train, y_train, cv=5, scoring='f1')\nprint(f'CV F1: {scores.mean():.3f} +/- {scores.std():.3f}')"),
        ("Replace cell 6 with a better plot", "eda.ipynb", 6,
         "import seaborn as sns\nimport matplotlib.pyplot as plt\n\nfig, axes = plt.subplots(2, 2, figsize=(14, 10))\n\nsns.histplot(df['value'], ax=axes[0, 0], kde=True)\naxes[0, 0].set_title('Distribution of Values')\n\nsns.boxplot(data=df, x='category', y='value', ax=axes[0, 1])\naxes[0, 1].set_title('Values by Category')\n\nsns.scatterplot(data=df, x='x', y='y', hue='label', ax=axes[1, 0])\naxes[1, 0].set_title('X vs Y by Label')\n\nsns.heatmap(df.corr(numeric_only=True), annot=True, ax=axes[1, 1], cmap='coolwarm')\naxes[1, 1].set_title('Correlation Matrix')\n\nplt.tight_layout()\nplt.show()"),
        ("Add a markdown explanation cell before the model evaluation", "report.ipynb", 7,
         "## Model Evaluation\n\nWe evaluate the trained model on the held-out test set using multiple metrics:\n- **Accuracy**: Overall classification correctness\n- **Precision/Recall/F1**: Per-class performance\n- **ROC-AUC**: Discrimination ability\n- **Confusion Matrix**: Error pattern analysis"),
    ]
    pairs = []
    for prompt, fp, cell, source in edits:
        pairs.append(make_pair(prompt, "NotebookEdit", {
            "file_path": fp,
            "cell_number": cell,
            "new_source": source,
        }))
    return pairs


def generate_multi_tool_examples() -> list[dict]:
    """Generate DPO pairs for multi-tool sequences."""
    pairs = []
    for ex in MULTI_TOOL_EXAMPLES:
        pairs.append(make_multi_pair(ex["prompt"], ex["tools"], ex["rejected"]))
    return pairs


def deduplicate(pairs: list[dict]) -> list[dict]:
    """Remove duplicate pairs based on prompt hash."""
    seen = set()
    unique = []
    for pair in pairs:
        key = hashlib.md5(pair["prompt"].encode()).hexdigest()
        if key not in seen:
            seen.add(key)
            unique.append(pair)
    return unique


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

def main():
    print("Generating synthetic tool-use training data...")
    print()

    all_pairs = []

    # 1. Seed examples from hand-written definitions
    seed = generate_seed_examples()
    print(f"  Seed examples:           {len(seed)}")
    all_pairs.extend(seed)

    # 2. Variations per tool
    read_var = generate_read_variations()
    print(f"  Read variations:         {len(read_var)}")
    all_pairs.extend(read_var)

    bash_var = generate_bash_variations()
    print(f"  Bash variations:         {len(bash_var)}")
    all_pairs.extend(bash_var)

    glob_var = generate_glob_variations()
    print(f"  Glob variations:         {len(glob_var)}")
    all_pairs.extend(glob_var)

    grep_var = generate_grep_variations()
    print(f"  Grep variations:         {len(grep_var)}")
    all_pairs.extend(grep_var)

    edit_var = generate_edit_variations()
    print(f"  Edit variations:         {len(edit_var)}")
    all_pairs.extend(edit_var)

    write_var = generate_write_variations()
    print(f"  Write variations:        {len(write_var)}")
    all_pairs.extend(write_var)

    ws_var = generate_websearch_variations()
    print(f"  WebSearch variations:    {len(ws_var)}")
    all_pairs.extend(ws_var)

    wf_var = generate_webfetch_variations()
    print(f"  WebFetch variations:     {len(wf_var)}")
    all_pairs.extend(wf_var)

    agent_var = generate_agent_variations()
    print(f"  Agent variations:        {len(agent_var)}")
    all_pairs.extend(agent_var)

    task_var = generate_taskcreate_variations()
    print(f"  TaskCreate variations:   {len(task_var)}")
    all_pairs.extend(task_var)

    nb_var = generate_notebook_variations()
    print(f"  NotebookEdit variations: {len(nb_var)}")
    all_pairs.extend(nb_var)

    # 3. Multi-tool sequences
    multi = generate_multi_tool_examples()
    print(f"  Multi-tool sequences:    {len(multi)}")
    all_pairs.extend(multi)

    # 4. Deduplicate
    unique = deduplicate(all_pairs)
    print(f"\n  Total before dedup:      {len(all_pairs)}")
    print(f"  Total after dedup:       {len(unique)}")

    # 5. Shuffle
    random.shuffle(unique)

    # 6. Write output
    os.makedirs(os.path.dirname(OUTPUT_PATH), exist_ok=True)
    with open(OUTPUT_PATH, "w", encoding="utf-8") as f:
        for pair in unique:
            f.write(json.dumps(pair, ensure_ascii=False) + "\n")

    print(f"\n  Output: {OUTPUT_PATH}")
    print(f"  Total pairs: {len(unique)}")

    # 7. Per-tool breakdown
    tool_counts = {}
    for pair in unique:
        tool = pair.get("tool") or ",".join(pair.get("tools", []))
        tool_counts[tool] = tool_counts.get(tool, 0) + 1

    print("\n  Per-tool breakdown:")
    for tool, count in sorted(tool_counts.items(), key=lambda x: -x[1]):
        print(f"    {tool:30s} {count:4d}")

    print("\nDone!")


if __name__ == "__main__":
    main()
