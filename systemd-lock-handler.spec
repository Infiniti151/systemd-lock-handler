%global debug_package %{nil}
%global _find_debuginfo_dwz_opts %{nil}
%global _build_id_links none

Name:           systemd-lock-handler
Version:        31
Release:        %autorelease
Summary:        Systemd user service for lock/unlock events
License:        ISC
URL:            https://github.com/Infiniti151/%{name}
BugURL:         https://github.com/Infiniti151/%{name}/issues

Source0:        %{url}/archive/v%{version}.tar.gz

BuildRequires:  systemd-rpm-macros
BuildRequires:  curl
BuildRequires:  file

ExclusiveArch:  x86_64 aarch64

%description
A systemd user service to handle lock/unlock events.

%prep
%autosetup
echo "=== Extracted Source Tarball ==="

%ifarch x86_64
%global elf_pattern ELF.*x86-64
%else
%global elf_pattern ELF.*ARM aarch64
%endif

echo "=== Fetching Pre-built %{_target_cpu} Binary from GitHub Releases ==="
curl -fsSL "%{url}/releases/download/v%{version}/%{name}-%{_target_cpu}" -o %{name}

if ! file %{name} | grep -q "%{elf_pattern}"; then
    echo "ERROR: Downloaded file is not a valid %{_target_cpu} ELF binary!"
    file %{name}
    exit 1
fi
chmod +x %{name}

%build
echo "=*=*=*> Running Build Phase <*=*=*="
sed "s|{{BIN_PATH}}|%{_bindir}/%{name}|g" dist/%{name}.service > dist/%{name}.service.ready

%check
echo "=*=*=*> Running Check Phase <*=*=*="
echo "=== Verifying downloaded %{_target_cpu} binary execution ==="
./%{name} --help

%install
echo "=*=*=*> Running Install Phase <*=*=*="
echo "Working directory: $(pwd)"
echo "Buildroot: %{buildroot}"

if [ ! -f %{name} ]; then
    echo "ERROR: Binary '%{name}' not found in $(pwd)!"
    ls -lh
    exit 1
fi

mkdir -p %{buildroot}%{_bindir}
mkdir -p %{buildroot}%{_userunitdir}

echo "=== Installing binary to %{buildroot}%{_bindir}/ ==="
install -m 755 %{name} %{buildroot}%{_bindir}/

echo "=== Installing systemd units to %{buildroot}%{_userunitdir}/ ==="
install -m 644 dist/%{name}.service.ready %{buildroot}%{_userunitdir}/%{name}.service
install -m 644 dist/*.target %{buildroot}%{_userunitdir}/

echo "=== Final Buildroot Contents ==="
find %{buildroot} -maxdepth 4 -not -path '*/.*'

echo "=*=*=*> Finished Install Phase - Moving to File Manifest <*=*=*="

%files
%license LICENCE
%doc README.md
%{_bindir}/%{name}
%{_userunitdir}/*.service
%{_userunitdir}/*.target

%post
%systemd_user_post %{name}.service

%preun
%systemd_user_preun %{name}.service

%postun
%systemd_user_postun %{name}.service

%changelog
* Thu Dec 10 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 31-1
- Added aarch64 binary, RPM and DEB release assets; binaries are now named `systemd-lock-handler-x86_64` and `systemd-lock-handler-aarch64`
- Added `-strict-unlock` flag (default on): `unlock.target` no longer fires for the unlock after a suspend. Use `-strict-unlock=false` to turn this off
- Fixed debouncing of repeated triggers
- Fixed a data race in the resume cooldown
- Fixed the screen lock state going stale when a lock event was ignored during suspend or resume
- Refactored the event handling and expanded unit tests

* Wed Dec 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 30-1
- Upgraded Go compiler environment from 1.27.4 to 1.27.5
- Updated `x/sys` from v0.50.0 to v0.51.0

* Wed Dec 02 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 29-1
- Updated `coreos/go-systemd` from v22.7.0 to v22.8.0

* Wed Nov 11 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 28-1
- Upgraded Go compiler environment from 1.27.3 to 1.27.4

* Tue Nov 10 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 27-1
- Updated `x/sys` from v0.49.0 to v0.50.0

* Tue Oct 20 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 26-1
- Upgraded Go compiler environment from 1.27.2 to 1.27.3

* Wed Oct 14 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 25-1
- Updated `godbus/dbus` from v5.2.3 to v5.2.4

* Mon Oct 12 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 24-1
- Updated `godbus/dbus` from v5.2.2 to v5.2.3

* Sat Oct 10 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 23-1
- Updated `x/sys` from v0.48.0 to v0.49.0

* Fri Oct 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 22-1
- Upgraded Go compiler environment from 1.27.1 to 1.27.2

* Wed Sep 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 21-1
- Updated `x/sys` from v0.47.0 to v0.48.0

* Wed Sep 02 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 20-1
- Upgraded Go compiler environment from 1.27.0 to 1.27.1

* Thu Aug 20 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 19-1
- Upgraded Go compiler environment from 1.26.6 to 1.27.0

* Fri Aug 14 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 18-1
- Upgraded Go compiler environment from 1.26.5 to 1.26.6

* Thu Jul 30 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 17-1
- Added `wake.target` for handling post-resume tasks
- Refactored target state transitions to use exclusive target switching
- Updated release workflow to extract notes from `CHANGELOG.md` and trigger COPR builds

* Thu Jul 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 16-1
- Updated `x/sys` from v0.46.0 to v0.47.0

* Wed Jul 08 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 15-1
- Upgraded Go compiler environment from 1.26.4 to 1.26.5

* Tue Jun 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 14-1
- Updated `x/sys` from 0.45.0 to 0.46.0

* Wed Jun 03 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 13-1
- Upgraded Go compiler environment from 1.26.3 to 1.26.4

* Fri May 22 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 12-1
- Updated `x/sys` from 0.44.0 to 0.45.0

* Tue May 19 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 11-1
- Updated to use a config file instead of a systemd drop-in file for setting flags

* Sat May 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 10-1
- Updated `x/sys` from 0.43.0 to 0.44.0

* Fri May 08 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 9-1
- Upgraded Go compiler environment from 1.26.2 to 1.26.3

* Thu Apr 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 8-1
- Updated `x/sys` from 0.42.0 to 0.43.0

* Wed Apr 08 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 7-1
- Upgraded Go compiler environment from 1.26.1 to 1.26.2

* Mon Apr 06 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 6-1
- Added block-sleep-lock flag to filter out lock/unlock events from suspend/resume.
- Decoupled sleep.target from lock.target

* Wed Mar 11 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 5-1
- Replaced D-Bus Lock signals with LockedHint property for more reliable detection
- Added command-line flags to toggle detection for events
- Added logic to debounce duplicate signals (especially duplicate lock signals during sleep event)

* Mon Mar 09 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 4-1
- Updated `x/sys` from 0.41.0 to 0.42.0

* Sat Mar 07 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 3-1
- Upgraded Go compiler environment from 1.26.0 to 1.26.1

* Tue Mar 03 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 2-1
- Updated `x/sys` from 0.27.0 to 0.41.0

* Sun Mar 01 2026 Infiniti151 <43163551+Infiniti151@users.noreply.github.com> - 1-1
- Initial release
