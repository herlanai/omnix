---
name: inspect-client
description: Identify the route requested by the client.
schedule: When diagnosing an HTTP route mismatch, alongside inspect-server.
---

Read client.go using read_file. Report the client route as the summary and
cite the exact file and line as evidence.
