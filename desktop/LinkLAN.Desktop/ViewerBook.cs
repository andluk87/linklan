using System.Buffers.Binary;
using System.IO;
using System.Text;

namespace LinkLAN.Desktop;

internal enum PortSource { Default, Address, Name, Manual, Conflict, Unavailable }
internal readonly record struct ViewerPort(int Port, PortSource Source)
{
    internal const int Standard = 4899;
    internal static readonly ViewerPort Default = new(Standard, PortSource.Default);
    internal static readonly ViewerPort Unavailable = new(Standard, PortSource.Unavailable);

    internal static bool TryManual(string text, out int port)
    {
        text = text.Trim();
        port = 0;
        return text.Length == 0 || (text.Length <= 5 && text.All(char.IsAsciiDigit) &&
            int.TryParse(text, out port) && port is > 0 and <= 65535);
    }
}

// Radmin Viewer 3, RPB v4. Public file layout and example:
// https://github.com/x-ViRKiS-x/RadminRpbParser/tree/f5a7dbbb14ac31c237c2cbd565bf30e8af7e5b9b
// Read-only. Only a numeric port can leave the lookup. The connection target
// always comes from LinkLAN, even when a name matches an old Radmin VPN entry.
internal static class ViewerBook
{
    const int RecordSize = 0x17fa, HeaderSize = 25, AddressOffset = 0x1328,
        TextBytes = 200, FolderOffset = 0x17ec, MaxBytes = 64 * 1024 * 1024;

    internal static string DefaultPath
    {
        get
        {
            var profile = Environment.GetFolderPath(Environment.SpecialFolder.ApplicationData);
            return Path.IsPathFullyQualified(profile) ? Path.Combine(profile, "Radmin", "radmin.rpb") : "";
        }
    }

    internal static ViewerPort Lookup(string path, string ip, string? uniqueName, int manual = 0)
    {
        if (manual is > 0 and <= 65535) return new(manual, PortSource.Manual);
        try
        {
            bool automatic = path.Length == 0;
            if (automatic) path = DefaultPath;
            if (!Path.IsPathFullyQualified(path) || path.StartsWith('\\') ||
                !path.EndsWith(".rpb", StringComparison.OrdinalIgnoreCase)) return ViewerPort.Unavailable;
            if (OperatingSystem.IsWindows() && (path.Length < 4 || path[1] != ':' || path[2] != '\\' ||
                path.AsSpan(3).Contains(':') || new DriveInfo(path[..3]).DriveType == DriveType.Network))
                return ViewerPort.Unavailable;
            if (automatic && !File.Exists(path)) return ViewerPort.Default;
            using var file = new FileStream(path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete,
                bufferSize: 1, FileOptions.RandomAccess);
            return Read(file, ip, uniqueName);
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or ArgumentException or NotSupportedException)
        {
            return ViewerPort.Unavailable;
        }
    }

    static string ReadField(ReadOnlySpan<byte> bytes)
    {
        int n = 0;
        while (n < bytes.Length && (bytes[n] != 0 || bytes[n + 1] != 0)) n += 2;
        return Encoding.Unicode.GetString(bytes[..n]).Trim();
    }

    internal static ViewerPort Read(Stream book, string ip, string? uniqueName)
    {
        if (book.Length is < HeaderSize or > MaxBytes) return ViewerPort.Unavailable;
        Span<byte> header = stackalloc byte[HeaderSize];
        book.ReadExactly(header);
        int bitmapSize = BinaryPrimitives.ReadInt32LittleEndian(header[16..]);
        int last = BinaryPrimitives.ReadInt32LittleEndian(header[20..]);
        if (BinaryPrimitives.ReadInt32LittleEndian(header) != 4 ||
            BinaryPrimitives.ReadInt32LittleEndian(header[12..]) != RecordSize ||
            bitmapSize is <= 0 or > 65536 || last < -1 || last >= bitmapSize ||
            HeaderSize + bitmapSize + (last + 1L) * RecordSize > book.Length)
            return ViewerPort.Unavailable;
        var active = new byte[bitmapSize];
        book.ReadExactly(active);
        Span<byte> fields = stackalloc byte[2 * TextBytes + 4];
        Span<byte> folder = stackalloc byte[2];
        int byIp = 0, byName = 0;
        for (int i = 0; i <= last; i++)
        {
            if (active[i] != 1) continue;
            long offset = HeaderSize + bitmapSize + i * RecordSize;
            book.Position = offset + FolderOffset;
            book.ReadExactly(folder);
            if (BinaryPrimitives.ReadUInt16LittleEndian(folder) != 0) continue;
            book.Position = offset + AddressOffset;
            book.ReadExactly(fields);
            int port = BinaryPrimitives.ReadInt32LittleEndian(fields[(2 * TextBytes)..]);
            if (port is < 1 or > 65535) continue;
            string address = ReadField(fields[..TextBytes]);
            if (address.Length == 0) continue;
            if (address == ip)
            {
                if (byIp != 0 && byIp != port) return new(0, PortSource.Conflict);
                byIp = port;
            }
            else if (!string.IsNullOrWhiteSpace(uniqueName) &&
                (uniqueName.Equals(address, StringComparison.OrdinalIgnoreCase) ||
                 uniqueName.Equals(ReadField(fields.Slice(TextBytes, TextBytes)), StringComparison.OrdinalIgnoreCase)))
            {
                // A second name match is ambiguous even if both entries use the same port.
                byName = byName == 0 ? port : -1;
            }
        }
        if (byIp > 0) return new(byIp, PortSource.Address);
        return byName > 0 ? new(byName, PortSource.Name) : ViewerPort.Default;
    }
}
