# Security: go-okx

- Keep secrets, private paths, internal project references and account data out of public files, fixtures, logs and reports.
- Use local fixtures; never contact live services from routine tests. Live network access, publication, tagging, committing and pushing require explicit authorization for that action.
- Signing material stays in the authentication layer and is never logged or copied into fixtures.
- Preserve the module path and public signatures unless the task specifically changes them.
- Report suspected leaks or vulnerabilities to the repository operator; do not disclose them outside the private workspace.
