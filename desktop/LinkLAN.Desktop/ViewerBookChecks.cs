using System.Buffers.Binary;
using System.IO;
using System.Text;

namespace LinkLAN.Desktop;

internal static class ViewerBookChecks
{
    const string Ip = "192.0.2.7", Name = "Игровой ПК";
    readonly record struct Entry(string Address, int Port, string Label = "", bool Active = true, bool Folder = false);

    // Synthetic RPB v4 header, active-entry map and fixed-size records.
    static byte[] Book(params Entry[] rows)
    {
        const int size = 0x17fa, header = 25;
        int map = Math.Max(1, rows.Length);
        var bytes = new byte[header + map + size * rows.Length];
        BinaryPrimitives.WriteInt32LittleEndian(bytes, 4);
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(12), size);
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(16), map);
        BinaryPrimitives.WriteInt32LittleEndian(bytes.AsSpan(20), rows.Length - 1);
        for (int i = 0; i < rows.Length; i++)
        {
            var row = rows[i];
            bytes[header + i] = (byte)(row.Active ? 1 : 0);
            var record = bytes.AsSpan(header + map + i * size, size);
            Encoding.Unicode.GetBytes(row.Address, record.Slice(0x1328, 200));
            Encoding.Unicode.GetBytes(row.Label, record.Slice(0x13f0, 200));
            BinaryPrimitives.WriteInt32LittleEndian(record[0x14b8..], row.Port);
            if (row.Folder) record[0x17ec] = 1;
        }
        return bytes;
    }

    static void Expect(string test, byte[] bytes, ViewerPort expected, string? name = Name)
    {
        using var stream = new MemoryStream(bytes, writable: false);
        var actual = ViewerBook.Read(stream, Ip, name);
        if (actual != expected) throw new InvalidOperationException($"RPB {test}: expected {expected}, got {actual}");
    }

    internal static void Run()
    {
        var ip = new Entry(Ip, 5100);
        var label = new Entry("192.0.2.1", 5200, " игровой пк ");
        var host = new Entry(Name, 5300);
        Expect("empty", Book(), new(4899, PortSource.Default));
        Expect("unique label", Book(label), new(5200, PortSource.Name));
        Expect("hostname", Book(host), new(5300, PortSource.Name));
        Expect("ambiguous device name", Book(label), ViewerPort.Default, null);
        Expect("duplicate labels", Book(label, label), ViewerPort.Default);
        Expect("duplicate name", Book(label, host), ViewerPort.Default);
        Expect("exact IP wins", Book(label, ip), new(5100, PortSource.Address));
        Expect("exact IP after duplicate names", Book(label, host, ip), new(5100, PortSource.Address));
        Expect("duplicate IP", Book(ip, ip, host), new(5100, PortSource.Address), null);
        Expect("IP conflict", Book(ip, label, new(Ip, 5101)), new(0, PortSource.Conflict));
        Expect("inactive and folders", Book(new(Ip, 1, Active: false), new(Ip, 2, Folder: true), label),
            new(5200, PortSource.Name));
        Expect("invalid ports", Book(new(Ip, -1), new(Ip, 0), new(Ip, 65536)), ViewerPort.Default);
        var data = Book(ip);
        Expect("short header", data[..24], ViewerPort.Unavailable);
        Expect("short record", data[..^1], ViewerPort.Unavailable);
        data[20] = 1;
        Expect("index outside bitmap", data, ViewerPort.Unavailable);
        data[20] = 0;
        data[0] = 5;
        Expect("unknown version", data, ViewerPort.Unavailable);
        data[0] = 4;
        data[12] = 0;
        Expect("unknown record size", data, ViewerPort.Unavailable);

        if (ViewerBook.Lookup("invalid", Ip, Name, 5101) != new ViewerPort(5101, PortSource.Manual))
            throw new InvalidOperationException("Manual port must take precedence over book lookup");
        foreach (var (text, expected) in new[] { (" ", 0), (" 1 ", 1), ("65535", 65535) })
            if (!ViewerPort.TryManual(text, out int port) || port != expected)
                throw new InvalidOperationException($"Rejected manual port '{text}'");
        foreach (var text in new[] { "-1", "0", "65536", "+1", "12.5", "1:2", "１２" })
            if (ViewerPort.TryManual(text, out _))
                throw new InvalidOperationException($"Accepted invalid manual port '{text}'");
    }
}
