$ErrorActionPreference = 'Stop'

Add-Type -AssemblyName System.Drawing

$csharp = @"
using System;
using System.Drawing;
using System.Drawing.Imaging;
using System.Linq;
using System.Runtime.InteropServices;

public static class TigerFilterBaker {
    private static double Clamp01(double v) {
        if (v < 0.0) return 0.0;
        if (v > 1.0) return 1.0;
        return v;
    }

    public static void BakeFile(string srcPath, string dstPath, bool isDark) {
        using (var src = new Bitmap(srcPath))
        using (var bmp = new Bitmap(src.Width, src.Height, PixelFormat.Format24bppRgb)) {
            using (var g = Graphics.FromImage(bmp)) {
                g.DrawImage(src, 0, 0, src.Width, src.Height);
            }
            var rect = new Rectangle(0, 0, bmp.Width, bmp.Height);
            var data = bmp.LockBits(rect, ImageLockMode.ReadWrite, PixelFormat.Format24bppRgb);
            try {
                int stride = data.Stride;
                int bytes = Math.Abs(stride) * bmp.Height;
                byte[] buf = new byte[bytes];
                Marshal.Copy(data.Scan0, buf, 0, bytes);

                const double s = 0.32;
                const double inv = 1.0 - s;
                const double m00 = 0.393 + 0.607 * inv, m01 = 0.769 * s, m02 = 0.189 * s;
                const double m10 = 0.349 * s, m11 = 0.686 + 0.314 * inv, m12 = 0.168 * s;
                const double m20 = 0.272 * s, m21 = 0.534 * s, m22 = 0.131 + 0.869 * inv;

                for (int y = 0; y < bmp.Height; y++) {
                    int rowOffset = y * stride;
                    for (int x = 0; x < bmp.Width; x++) {
                        int idx = rowOffset + x * 3;
                        // Format24bppRgb byte order: B, G, R
                        double b = buf[idx] / 255.0;
                        double gVal = buf[idx + 1] / 255.0;
                        double r = buf[idx + 2] / 255.0;

                        if (isDark) {
                            // contrast(1.12) brightness(1.05)
                            r = Clamp01(1.05 * Clamp01(1.12 * r - 0.06));
                            gVal = Clamp01(1.05 * Clamp01(1.12 * gVal - 0.06));
                            b = Clamp01(1.05 * Clamp01(1.12 * b - 0.06));
                        } else {
                            // invert(1) sepia(0.32) contrast(1.12)
                            double r1 = 1.0 - r;
                            double g1 = 1.0 - gVal;
                            double b1 = 1.0 - b;

                            double r2 = Clamp01(m00 * r1 + m01 * g1 + m02 * b1);
                            double g2 = Clamp01(m10 * r1 + m11 * g1 + m12 * b1);
                            double b2 = Clamp01(m20 * r1 + m21 * g1 + m22 * b1);

                            r = Clamp01(1.12 * r2 - 0.06);
                            gVal = Clamp01(1.12 * g2 - 0.06);
                            b = Clamp01(1.12 * b2 - 0.06);
                        }

                        buf[idx] = (byte)Math.Round(b * 255.0);
                        buf[idx + 1] = (byte)Math.Round(gVal * 255.0);
                        buf[idx + 2] = (byte)Math.Round(r * 255.0);
                    }
                }
                Marshal.Copy(buf, 0, data.Scan0, bytes);
            } finally {
                bmp.UnlockBits(data);
            }

            var jpegCodec = ImageCodecInfo.GetImageEncoders().First(c => c.FormatID == ImageFormat.Jpeg.Guid);
            using (var encParams = new EncoderParameters(1)) {
                encParams.Param[0] = new EncoderParameter(Encoder.Quality, 88L);
                bmp.Save(dstPath, jpegCodec, encParams);
            }
        }
    }
}
"@

Add-Type -TypeDefinition $csharp -ReferencedAssemblies System.Drawing

$assetsDir = Join-Path $PSScriptRoot '..\web\assets'
$bases = @('imperial-tiger-bg', 'imperial-tiger-bg-2', 'imperial-tiger-bg-3')

foreach ($name in $bases) {
    $src = Join-Path $assetsDir "$name.jpg"
    $dstDark = Join-Path $assetsDir "$name-dark.jpg"
    $dstLight = Join-Path $assetsDir "$name-light.jpg"
    [TigerFilterBaker]::BakeFile($src, $dstDark, $true)
    [TigerFilterBaker]::BakeFile($src, $dstLight, $false)
    Write-Output "Baked $name -> dark & light"
}
