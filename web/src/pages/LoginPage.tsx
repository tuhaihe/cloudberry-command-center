/*
 * Licensed to the Apache Software Foundation (ASF) under one or more
 * contributor license agreements. See the NOTICE file distributed
 * with this work for additional information regarding copyright
 * ownership. The ASF licenses this file to You under the Apache
 * License, Version 2.0 (the "License"); you may not use this file
 * except in compliance with the License. You may obtain a copy of the
 * License at
 *
 *    http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
 * implied. See the License for the specific language governing
 * permissions and limitations under the License.
 */

import { useState, type FormEvent } from "react";
import { useLocation } from "react-router-dom";
import { Alert, Button, Card, Divider, Input, Space, Typography } from "antd";
import { LockOutlined, LoginOutlined, UserOutlined } from "@ant-design/icons";
import { ApiError } from "../api/client";
import { useAuth } from "../contexts/AuthContext";
import { useTheme } from "../contexts/ThemeContext";
import { getColors, FONT_UI } from "../theme";
import { ssoErrorText, ssoLoginUrl } from "../sso";

const { Title, Text } = Typography;

export default function LoginPage() {
  const { login, databaseLogin, providers, notice, ssoError } = useAuth();
  const { pathname, search } = useLocation();
  const { mode } = useTheme();
  const colors = getColors(mode);
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (!username.trim()) {
      setError("Enter a Cloudberry role name");
      return;
    }
    setLoading(true);
    setError(null);
    try {
      await login(username.trim(), password);
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Unable to sign in");
    } finally {
      setLoading(false);
    }
  };

  return (
    <div
      style={{
        minHeight: "100vh",
        display: "flex",
        alignItems: "center",
        justifyContent: "center",
        padding: 24,
        background: colors.bgMain,
      }}
    >
      <Card style={{ width: 400 }} styles={{ body: { padding: 32 } }}>
        <Space direction="vertical" size={6} style={{ width: "100%", marginBottom: 24 }}>
          <Text style={{ color: colors.brandOrange, fontFamily: FONT_UI, fontWeight: 700 }}>
            Apache Cloudberry
          </Text>
          <Title level={2} style={{ margin: 0 }}>
            Sign in
          </Title>
          <Text type="secondary">Command Center</Text>
        </Space>

        <Space direction="vertical" size={12} style={{ width: "100%" }}>
          {notice === "ended" && (
            <Alert type="info" showIcon message="Your session has ended. Sign in again to return to this page." />
          )}
          {notice === "signed-out" && providers.length > 0 && (
            <Alert
              type="info"
              showIcon
              message="You are signed out of Command Center. You may still be signed in at your identity provider."
            />
          )}
          {ssoError !== null && <Alert type="error" showIcon message={ssoErrorText(ssoError)} />}
          {!databaseLogin && providers.length === 0 && (
            <Alert
              type="warning"
              showIcon
              message="No sign-in method is configured. Ask an administrator to check the auth settings."
            />
          )}
          {providers.map((provider) => (
            <Button
              key={provider.name}
              type={databaseLogin ? "default" : "primary"}
              size="large"
              icon={<LoginOutlined />}
              href={ssoLoginUrl(provider.name, pathname + search)}
              block
            >
              <span style={{ overflow: "hidden", textOverflow: "ellipsis" }}>Sign in with {provider.displayName}</span>
            </Button>
          ))}
        </Space>

        {databaseLogin && (
        <form onSubmit={submit}>
          {providers.length > 0 && <Divider plain>or use a database password</Divider>}
          <Space direction="vertical" size={12} style={{ width: "100%", marginTop: providers.length > 0 ? 0 : 12 }}>
            {error && <Alert type="error" showIcon message={error} />}
            <Input
              size="large"
              prefix={<UserOutlined />}
              placeholder="Cloudberry database role"
              value={username}
              onChange={(event) => setUsername(event.target.value)}
              autoFocus
              autoComplete="username"
            />
            <Input.Password
              size="large"
              prefix={<LockOutlined />}
              placeholder="Password"
              value={password}
              onChange={(event) => setPassword(event.target.value)}
              autoComplete="current-password"
            />
            <Button type="primary" size="large" htmlType="submit" loading={loading} block>
              Sign in
            </Button>
          </Space>
        </form>
        )}

        <Text type="secondary" style={{ display: "block", marginTop: 20, fontSize: 12 }}>
          You sign in as a Cloudberry database role. Role membership maps to
          Basic (read-only), Operator (management actions), or Admin permissions.
        </Text>
      </Card>
    </div>
  );
}
