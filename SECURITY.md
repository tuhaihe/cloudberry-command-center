<!--
  Licensed to the Apache Software Foundation (ASF) under one
  or more contributor license agreements.  See the NOTICE file
  distributed with this work for additional information
  regarding copyright ownership.  The ASF licenses this file
  to you under the Apache License, Version 2.0 (the
  "License"); you may not use this file except in compliance
  with the License.  You may obtain a copy of the License at

   http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing,
  software distributed under the License is distributed on an
  "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
  KIND, either express or implied.  See the License for the
  specific language governing permissions and limitations
  under the License.
-->

# Security Policy

The Apache Security Team handles all security issues across Apache projects and
coordinates the response to vulnerabilities. For details on the vulnerability
handling process, supported versions, and what is considered a security issue,
visit: https://www.apache.org/security/.

## Do not

For better collaboration, we hope you:

- DO NOT report non-security-impacting bugs through this channel. If you have
  any questions on using, development, please use [GitHub
  Issues](https://github.com/apache/cloudberry-command-center/issues),
  [Discussions](https://github.com/apache/cloudberry/discussions), [Dev mailing
  list](https://cloudberry.apache.org/community/mailing-lists) or
  [Slack](https://inviter.co/apache-cloudberry) instead.
- DO NOT report security issues on public GitHub Issues, Jira tickets, mailing
  lists, or other public forums.

## Reporting Security Issues

Send your report to: [security@apache.org](mailto:security@apache.org).

Please send one plain-text email per vulnerability with the following and
additional information as necessary (as much as you can provide):

- Description of the vulnerability
- Steps to reproduce
- Affected versions
- Potential impact
- Any known mitigations
- (Optional) Suggested fix

## Limiting What Users See

By default every database role that can log in to the Web UI sees the SQL text of all
users. Set `auth.default_role: self` where users should not see each other's SQL. See
[Web UI authentication](README.md#web-ui-authentication), also for the interfaces that
this setting does not cover, such as gRPC.

## Single Sign-On

Whoever controls the identity provider can sign in to Command Center as any database role
that the settings allow. See [the setup](README.md#single-sign-on-openid-connect).

What Command Center does:

- Authorization code flow with PKCE. State, nonce and verifier are new for each login and
  kept in an `HttpOnly` cookie, so an answer is accepted only in the browser that asked.
- It checks signature, issuer, audience, expiry and nonce of the ID token, with the keys
  that the provider publishes over TLS.
- Each provider has its own redirect URL, so one provider cannot use a code of another.
- After login it goes only to a page of Command Center itself.
- Superusers and the service account are refused unless `allow_superusers` is set.
- Users see a short text. The reason is in the server log and the audit log, without the
  client secret, codes or tokens.

What you have to do:

- Choose a `username_claim` that users cannot change themselves. If users can edit it, they
  can become another role. With several providers, each of them can name every role.
- Limit who may sign in, with `allowed_groups` or at the provider.
- Keep the client secret in an environment variable, or make the config file readable for
  the service user only.
- Register the exact redirect URL at the provider, without wildcards.
- `pg_hba.conf` does not apply to these logins, and a user who was disabled at the provider
  keeps an open session until `session_ttl` ends.

## Public Discussion

For general security questions or discussions, please use the development
mailing list: [dev@cloudberry.apache.org](mailto:dev@cloudberry.apache.org)

## Preferred Languages

We prefer all communications to be in English.
