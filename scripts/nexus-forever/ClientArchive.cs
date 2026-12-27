// Read only the WildStar formats used by the preview. Nexus.Archive's decoder
// calls a constructor removed in SharpCompress 0.48, so request the raw stream.
using System;
using System.Buffers.Binary;
using System.IO;
using Nexus.Archive;
using SharpCompress.Compressors.LZMA;

namespace NexusForever.MapGenerator;

internal static class ClientArchive
{
    internal static Stream Open(Archive archive, IArchiveFileEntry entry)
    {
        const int limit = 256 * 1024 * 1024;
        if (entry.UncompressedSize is < 0 or > limit || entry.CompressedSize is < 0 or > limit)
            throw new InvalidDataException("Invalid client asset size.");

        using Stream input = archive.OpenFileStream(entry, false);
        byte[] data = new byte[checked((int)entry.UncompressedSize)];
        switch ((int)entry.Flags)
        {
            case 1:
                input.ReadExactly(data);
                break;
            case 5:
                byte[] properties = new byte[5];
                input.ReadExactly(properties);
                if (BinaryPrimitives.ReadUInt32LittleEndian(properties.AsSpan(1)) > limit)
                    throw new InvalidDataException("Invalid dictionary size.");
                using (var stream = LzmaStream.Create(properties, input, -1, data.Length, true))
                    stream.ReadExactly(data);
                break;
            default:
                throw new InvalidDataException("Unsupported client asset format.");
        }
        return new MemoryStream(data, false);
    }
}
