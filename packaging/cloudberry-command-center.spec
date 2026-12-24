# Licensed to the Apache Software Foundation (ASF) under one or more
# contributor license agreements. See the NOTICE file distributed
# with this work for additional information regarding copyright
# ownership. The ASF licenses this file to You under the Apache
# License, Version 2.0 (the "License"); you may not use this file
# except in compliance with the License. You may obtain a copy of the
# License at
#
#    http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or
# implied. See the License for the specific language governing
# permissions and limitations under the License.

# Use `make rpm`, which builds the binary first and passes these macros.
%{!?cc_source:%{error:cc_source is not set, build with make rpm}}
%{!?cc_version:%{error:cc_version is not set, build with make rpm}}
%{!?cc_release:%{error:cc_release is not set, build with make rpm}}

%global app cloudberry-command-center
# The Go binary is static and already stripped.
%global debug_package %{nil}
%global _build_id_links none

Name:           apache-%{app}-incubating
Version:        %{cc_version}
# No dist tag: one static binary serves Rocky Linux 8, 9 and 10.
Release:        %{cc_release}
Summary:        Command Center for Apache Cloudberry (Incubating)
License:        Apache-2.0
URL:            https://cloudberry.apache.org
Vendor:         Apache Cloudberry (Incubating)
BuildRequires:  make
BuildRequires:  systemd
%{?systemd_requires}

%description
Diagnostic and monitoring agent with a web UI for Apache Cloudberry clusters.
The same package runs as coordinator or segment agent, depending on its config.

Apache Cloudberry is an effort undergoing incubation at The Apache Software
Foundation (ASF), sponsored by the Apache Incubator. See DISCLAIMER.

%install
make -C %{cc_source} install DESTDIR=%{buildroot} UNITDIR=%{_unitdir}

%post
%systemd_post %{app}.service

%preun
%systemd_preun %{app}.service

%postun
%systemd_postun_with_restart %{app}.service

%files
/usr/bin/%{app}
%{_unitdir}/%{app}.service
# The active config is created by the administrator and not owned by the
# package, so neither an upgrade nor a removal touches it.
%dir /etc/%{app}
/usr/share/%{app}
