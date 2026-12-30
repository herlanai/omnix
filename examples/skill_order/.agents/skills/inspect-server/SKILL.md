---
name: inspect-server
description: Identify the route registered by the server.
schedule: When diagnosing an HTTP route mismatch, alongside inspect-client.
---

Read server.go using read_file. Report the server route as the summary and
cite the exact file and line as evidence.
