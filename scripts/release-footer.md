## インストール（Linux / macOS）

```bash
V=@VERSION@
F=narikiri-$V-linux-amd64          # linux-arm64 / darwin-amd64 / darwin-arm64
B=https://github.com/outsider-science-lab/narikiri/releases/download/$V

curl -f -sSL -o "$F" "$B/$F"
curl -f -sSL -o SHA256SUMS "$B/SHA256SUMS"
sha256sum --ignore-missing -c SHA256SUMS &&
  install -m 755 "$F" ~/.local/bin/narikiri
```

## インストール（Windows / PowerShell）

```powershell
$V = "@VERSION@"
$F = "narikiri-$V-windows-amd64.exe"   # arm64 は narikiri-$V-windows-arm64.exe
$B = "https://github.com/outsider-science-lab/narikiri/releases/download/$V"

Invoke-WebRequest -Uri "$B/$F" -OutFile $F
Invoke-WebRequest -Uri "$B/SHA256SUMS" -OutFile SHA256SUMS

# SHA256SUMS の該当行と照合する
$expected = (Get-Content SHA256SUMS | Where-Object { $_ -like "*$F" }).Split()[0]
if ((Get-FileHash $F -Algorithm SHA256).Hash -ne $expected.ToUpper()) {
  throw "チェックサムが一致しません"
}

New-Item -ItemType Directory -Force "$env:LOCALAPPDATA\Programs\narikiri" | Out-Null
Move-Item -Force $F "$env:LOCALAPPDATA\Programs\narikiri\narikiri.exe"
```

`%LOCALAPPDATA%\Programs\narikiri` を PATH に加えれば、どこからでも `narikiri` で呼べる。

## ソースから入れる

```bash
go install github.com/outsider-science-lab/narikiri@@VERSION@
```

この入れ方ではバージョンが埋め込まれず、`narikiri -v` は `dev` と表示する。

## 収録バイナリ

| ファイル | OS / アーキテクチャ |
| --- | --- |
| `narikiri-@VERSION@-linux-amd64` | Linux x86-64 |
| `narikiri-@VERSION@-linux-arm64` | Linux arm64 |
| `narikiri-@VERSION@-darwin-amd64` | macOS Intel |
| `narikiri-@VERSION@-darwin-arm64` | macOS Apple Silicon |
| `narikiri-@VERSION@-windows-amd64.exe` | Windows x86-64 |
| `narikiri-@VERSION@-windows-arm64.exe` | Windows arm64 |

いずれも `CGO_ENABLED=0`、@GO_VERSION@ でビルド。使い方は [README](https://github.com/outsider-science-lab/narikiri/blob/@VERSION@/README.md) を参照。
