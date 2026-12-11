# megrez-winocr.ps1 — megrez · Windows 系统 OCR 适配器（WinRT，零第三方依赖）
#
# 输出与 mac 侧 megrez-vision 一致的 JSON：
#   {"pages":[{"page":1,"lines":[{"text":..,"x":..,"y":..,"w":..,"h":..,"conf":..}]}]}
# 坐标单位：PDF 点（pt），原点在页面左下角，与文字层抽取使用同一坐标系。
#
# 用法：powershell -NoProfile -ExecutionPolicy Bypass -File megrez-winocr.ps1 `
#         -Path C:\a.pdf -Pages 1,3 -Scale 3.0 -Lang zh-Hans,en-US
# 退出码：0 成功 | 2 参数/文件错 | 3 系统 OCR 语言缺失 | 4 渲染或识别失败
#
# 依赖 Windows PowerShell 5.1（Win10/11 自带）的 WinRT 投影。
# ⚠️ 本文件必须以「UTF-8 with BOM」保存：PowerShell 5.1 把无 BOM 的 UTF-8 当 ANSI 解析，
#    中文注释变乱码后整个脚本会静默不执行。

param(
  [Parameter(Mandatory = $true)][string]$Path,
  [string]$Pages = "",
  [double]$RenderScale = 3.0,
  [string]$Lang = "zh-Hans,en-US"
)

$ErrorActionPreference = "Stop"
[Console]::OutputEncoding = [System.Text.Encoding]::UTF8

function Fail([int]$code, [string]$msg) {
  [Console]::Error.WriteLine("ERROR: $msg")
  $j = '{"pages":[],"error":"' + ($msg -replace '\\', '\\' -replace '"', '\"' -replace "`r?`n", " ") + '"}'
  [Console]::Out.WriteLine($j)
  exit $code
}

function JStr([string]$s) {
  if ($null -eq $s) { return '""' }
  $s = $s -replace '\\', '\\' -replace '"', '\"' -replace "`r", ' ' -replace "`n", ' '
  return '"' + $s + '"'
}

if (-not (Test-Path -LiteralPath $Path)) { Fail 2 "文件不存在: $Path" }
$abs = (Resolve-Path -LiteralPath $Path).Path

Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime]
$null = [Windows.Storage.Streams.InMemoryRandomAccessStream, Windows.Storage.Streams, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType = WindowsRuntime]
$null = [Windows.Media.Ocr.OcrEngine, Windows.Media.Ocr, ContentType = WindowsRuntime]
$null = [Windows.Data.Pdf.PdfDocument, Windows.Data.Pdf, ContentType = WindowsRuntime]
$null = [Windows.Data.Pdf.PdfPageRenderOptions, Windows.Data.Pdf, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapEncoder, Windows.Graphics.Imaging, ContentType = WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType = WindowsRuntime]

$asTaskOp = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq "AsTask" -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq "IAsyncOperation``1"
} | Select-Object -First 1
$asTaskAction = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq "AsTask" -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq "IAsyncAction"
} | Select-Object -First 1

function AwaitOp($op, [Type]$resultType) {
  $task = $asTaskOp.MakeGenericMethod($resultType).Invoke($null, @($op))
  $task.Wait() | Out-Null
  return $task.Result
}
function AwaitAction($op) {
  $task = $asTaskAction.Invoke($null, @($op))
  $task.Wait() | Out-Null
}

# ---- OCR 引擎：按 Lang 顺序尝试，再退用户配置 ----
$engine = $null
foreach ($tag in ($Lang -split ",")) {
  $t = $tag.Trim()
  if (-not $t) { continue }
  try { $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage([Windows.Globalization.Language]::new($t)) } catch { }
  if ($engine) { break }
}
if (-not $engine) {
  try { $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages() } catch { }
}
if (-not $engine) {
  $langs = [Windows.Media.Ocr.OcrEngine]::AvailableRecognizerLanguages
  $list = ($langs | ForEach-Object { $_.LanguageTag }) -join ", "
  Fail 3 "系统 OCR 语言缺失（可用: $list）。请在 Windows 设置 → 时间和语言 → 语言 里添加中文 OCR 组件。"
}

$maxDim = 0
try { $maxDim = [int][Windows.Media.Ocr.OcrEngine]::MaxImageDimension } catch { }
if ($maxDim -le 0) { $maxDim = 2600 }

# 识别一张位图，返回 JSON 片段：{"lines":[...]}
function Ocr-Stream($stream, [double]$ptScale, [double]$pageH) {
  $decoder = AwaitOp ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
  $bmp = AwaitOp ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
  $result = AwaitOp ($engine.RecognizeAsync($bmp)) ([Windows.Media.Ocr.OcrResult])
  $sb = New-Object System.Text.StringBuilder
  [void]$sb.Append('"lines":[')
  $first = $true
  foreach ($line in $result.Lines) {
    $x1 = [double]::MaxValue; $y1 = [double]::MaxValue; $x2 = 0.0; $y2 = 0.0
    foreach ($word in $line.Words) {
      $r = $word.BoundingRect
      if ($r.X -lt $x1) { $x1 = $r.X }
      if ($r.Y -lt $y1) { $y1 = $r.Y }
      if (($r.X + $r.Width) -gt $x2) { $x2 = $r.X + $r.Width }
      if (($r.Y + $r.Height) -gt $y2) { $y2 = $r.Y + $r.Height }
    }
    if ($x1 -eq [double]::MaxValue) { continue }
    if (-not $first) { [void]$sb.Append(',') }
    $first = $false
    $px = $x1; $py = $y1; $pw = $x2 - $x1; $ph = $y2 - $y1
    $pt = $ptScale
    # 位图原点在左上、y 向下；转为 PDF 点（左下原点）
    $sb.Append('{"text":') | Out-Null
    [void]$sb.Append((JStr $line.Text))
    $w0 = $pw / $pt; $h0 = $ph / $pt
    $x0 = $px / $pt
    $yy = $pageH - ($py + $ph) / $pt
    [void]$sb.AppendFormat(',"x":{0:F2},"y":{1:F2},"w":{2:F2},"h":{3:F2},"conf":-1', $x0, $yy, $w0, $h0)
    [void]$sb.Append('}')
  }
  [void]$sb.Append(']')
  return $sb.ToString()
}

try {
  $ext = [System.IO.Path]::GetExtension($abs).TrimStart(".").ToLowerInvariant()
  $want = @{}
  if ($Pages) { foreach ($p in ($Pages -split ",")) { if ($p.Trim()) { $want[[int]$p.Trim()] = $true } } }

  $file = AwaitOp ([Windows.Storage.StorageFile]::GetFileFromPathAsync($abs)) ([Windows.Storage.StorageFile])
  $pdf = AwaitOp ([Windows.Data.Pdf.PdfDocument]::LoadFromFileAsync($file)) ([Windows.Data.Pdf.PdfDocument])
  $total = $pdf.PageCount
  $sb = New-Object System.Text.StringBuilder
  [void]$sb.Append('{"pages":[')
  $firstPage = $true
  for ($i = 0; $i -lt $total; $i++) {
    $pageNo = $i + 1
    if ($want.Count -gt 0 -and -not $want.ContainsKey($pageNo)) { continue }
    $page = $pdf.GetPage($i)
    $size = $page.Size
    $dipW = [double]$size.Width
    $dipH = [double]$size.Height
    $w = [int][Math]::Round($dipW * $RenderScale)
    $h = [int][Math]::Round($dipH * $RenderScale)
    $fit = [Math]::Min(1.0, $maxDim / [Math]::Max($w, $h))
    $opts = [Windows.Data.Pdf.PdfPageRenderOptions]::new()
    $opts.BitmapEncoderId = [Windows.Graphics.Imaging.BitmapEncoder]::PngEncoderId
    $opts.DestinationWidth = [uint32][Math]::Max(1, [Math]::Round($w * $fit))
    $opts.DestinationHeight = [uint32][Math]::Max(1, [Math]::Round($h * $fit))
    $ms = [Windows.Storage.Streams.InMemoryRandomAccessStream]::new()
    $rendered = $false
    try { AwaitAction ($page.RenderToStreamAsync($ms, $opts)); $rendered = $true } catch { }
    if (-not $rendered) {
      $ms = [Windows.Storage.Streams.InMemoryRandomAccessStream]::new()
      AwaitAction ($page.RenderToStreamAsync($ms))
      $fit = 1.0
    }
    $null = $ms.Seek(0)
    # 位图尺寸 / 页面 DIP = 实际像素密度；OCR 框是像素，除以它得到 pt
    $bitmapPxPerPt = $RenderScale * $fit
    if ($bitmapPxPerPt -le 0) { $bitmapPxPerPt = 1.0 }
    $body = Ocr-Stream $ms $bitmapPxPerPt $dipH
    $ms.Dispose()
    $page.Dispose()

    if (-not $firstPage) { [void]$sb.Append(',') }
    $firstPage = $false
    # 重新修正 y：位图 y 向下，改为页面高度 - (y + h)
    [void]$sb.Append('{"page":' + $pageNo + ',')
    [void]$sb.Append($body)
    [void]$sb.Append('}')
  }
  [void]$sb.Append(']}')
  [Console]::Out.WriteLine($sb.ToString())
}
catch {
  Fail 4 "识别失败（$($_.Exception.Message)）"
}
exit 0
