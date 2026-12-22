// The screen of an Android device, by Miracast (Smart View on a Samsung). Windows has a whole receiver built in; this
// program asks it to listen and saves the pictures it gets, for miracast.go. It is a program of its own because Windows
// allows Miracast only on the desktop of a user who is logged in, not in a service. `botfingers setup android` compiles
// it with the C# compiler that is part of Windows (C# 5).
//
// In its folder: frames/NNNNNNNN.jpg, the last 60 pictures that differ, without the black bars; state, one line,
// written every second (see State); miracast.log.
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Runtime.InteropServices;
using System.Threading;
using Windows.Foundation;
using Windows.Graphics.Imaging;
using Windows.Media.Miracast;
using Windows.Storage.Streams;

static class Program
{
    static string dir;
    static readonly object logging = new object();

    static void Log(string s)
    {
        lock (logging) File.AppendAllText(Path.Combine(dir, "miracast.log"), DateTime.Now.ToString("yyyy-MM-dd HH:mm:ss.fff ") + s + "\r\n");
    }

    static void Main()
    {
        dir = AppDomain.CurrentDomain.BaseDirectory;
        bool first;
        using (new Mutex(true, "botfingers-miracast", out first))
        {
            if (!first) return;
            File.Delete(Path.Combine(dir, "miracast.log"));
            Check(MFStartup(0x20070, 0));
            Hurry();
            Directory.CreateDirectory(Path.Combine(dir, "frames"));
            foreach (var f in Directory.GetFiles(Path.Combine(dir, "frames"))) File.Delete(f);
            new Thread(SaveFrames) { IsBackground = true }.Start();
            for (; ; Thread.Sleep(3000))
            {
                try { Listen("botfingers"); }
                catch (Exception e)
                {
                    var why = e.Message.Trim();
                    Log("not listening: " + why);
                    State("broken", why);
                }
            }
        }
    }

    // Hurry: video that waits is late, or lost, and Windows slows down programs without a window.
    static void Hurry()
    {
        using (var me = Process.GetCurrentProcess())
        {
            me.PriorityClass = ProcessPriorityClass.High;
            var never = new[] { 1, 1 | 4, 0 }; // version; power throttling and coarse timers: ours to say; off
            SetProcessInformation(me.Handle, 4, never, 12);
        }
        timeBeginPeriod(1);
    }

    [DllImport("kernel32.dll")]
    static extern bool SetProcessInformation(IntPtr process, int what, int[] value, int size);
    [DllImport("winmm.dll")]
    static extern int timeBeginPeriod(int ms);

    // State is what miracast.go reads: "none", "pin PIN NAME" while an unknown device must type the PIN, "on NAME ID", or
    // "broken WHY", with tabs between. If it is old, this program is not running.
    static void State(params string[] words)
    {
        try { File.WriteAllText(Path.Combine(dir, "state"), string.Join("\t", words.Select(w => w.Replace('\t', ' ').Replace('\r', ' ').Replace('\n', ' '))) + "\n"); }
        catch (IOException) { } // being read: the next one gets through
    }

    static T Wait<T>(IAsyncOperation<T> op)
    {
        using (var done = new ManualResetEventSlim())
        {
            op.Completed = (o, s) => done.Set();
            done.Wait();
        }
        return op.GetResults(); // throws what went wrong
    }

    static void Do(IAsyncAction op)
    {
        using (var done = new ManualResetEventSlim())
        {
            op.Completed = (o, s) => done.Set();
            done.Wait();
        }
        op.GetResults();
    }

    static void Listen(string name)
    {
        var state = new[] { "none" };
        bool lost = false;
        var receiver = new MiracastReceiver();
        var settings = receiver.GetDefaultSettings();
        settings.FriendlyName = name;
        settings.AuthorizationMethod = MiracastReceiverAuthorizationMethod.PinDisplayRequired; // or anyone near could show us a screen
        settings.RequireAuthorizationFromKnownTransmitters = false;
        var applied = Wait(receiver.DisconnectAllAndApplySettingsAsync(settings));
        if (applied.ExtendedError != null) throw applied.ExtendedError;
        using (var session = Wait(receiver.CreateSessionAsync(null)))
        {
            session.AllowConnectionTakeover = true; // a phone that lost us and comes back
            session.MaxSimultaneousConnections = 1;
            session.ConnectionCreated += (s, e) =>
            {
                Log("connection from " + e.Connection.Transmitter.Name + (e.Pin == "" ? "" : ", asked for a PIN"));
                if (e.Pin != "") state = new[] { "pin", e.Pin, e.Connection.Transmitter.Name };
            };
            session.MediaSourceCreated += (s, e) =>
            {
                var t = e.Connection.Transmitter;
                Log("screen of " + t.Name + " at " + e.MediaSource.Uri);
                Play(e.MediaSource.Uri.OriginalString, why => { Log("the screen stopped: " + why); lost = true; });
                state = new[] { "on", t.Name, t.MacAddress };
            };
            session.Disconnected += (s, e) =>
            {
                Log("disconnected " + e.Connection.Transmitter.Name);
                Play(null, null);
                state = new[] { "none" };
            };
            var started = Wait(session.StartAsync());
            if (started.ExtendedError != null) throw started.ExtendedError;
            Log("listening as " + name);
            for (int off = 0; off < 5 && !lost; Thread.Sleep(1000)) // Wi-Fi off, or back from sleep: start anew
            {
                off = receiver.GetStatus().ListeningStatus == MiracastReceiverListeningStatus.NotListening ? off + 1 : 0;
                State(state);
            }
            Play(null, null);
        }
        if (lost) return; // Windows does not always notice itself that the device is gone
        throw new Exception("Windows stopped listening (is Wi-Fi off?)");
    }

    // The picture. Windows' Miracast source gives pictures only to its playback engine (a Media Foundation source reader waits
    // for ever), so it is that one, asked for new frames at our own pace. The usual MediaPlayer round it can't be used: it
    // waits for the monitor's refresh, and spends a whole processor core while the monitor sleeps.
    // Read keeps only the newest frame, for SaveFrames: old ones are of no use.
    class Picture { public byte[] Pixels; public int Width, Height; } // blue, green, red, nothing

    static readonly object frame = new object();
    static readonly AutoResetEvent fresh = new AutoResetEvent(false);
    static Picture newest;
    static int reading; // which screen is read: an older Read ends

    static void Play(string url, Action<string> failed)
    {
        int me = Interlocked.Increment(ref reading);
        if (url == null) return;
        new Thread(() =>
        {
            try { Read(url, () => me == reading); }
            catch (Exception e) { if (me == reading) failed(e.Message.Trim()); }
        }) { IsBackground = true }.Start();
    }

    static void Read(string url, Func<bool> wanted)
    {
        const int forceMute = 4, realTime = 8;
        var events = new Events();
        IntPtr options, engine, bitmap = IntPtr.Zero;
        Check(MFCreateAttributes(out options, 2));
        var key = new Guid("c60381b8-83a4-41f8-a3d0-de05076849a9"); // MF_MEDIA_ENGINE_CALLBACK
        Check(Method<SetUnknown>(options, 27)(options, ref key, events));
        key = new Guid("5066893c-8cf9-42bc-8b8a-472212e52726"); // MF_MEDIA_ENGINE_VIDEO_OUTPUT_FORMAT
        Check(Method<SetUInt32>(options, 21)(options, ref key, 87)); // DXGI_FORMAT_B8G8R8A8_UNORM
        var factory = Create("b44392da-499b-446b-a4cb-005fead0e6d5", "4d645ace-26aa-4688-9be1-df3516990b93"); // MFMediaEngineClassFactory
        Check(Method<CreateInstance>(factory, 3)(factory, forceMute | realTime, options, out engine));
        var imaging = Create("cacaf262-9370-4615-a13b-9f5539da4c0a", "ec5ec8a9-c395-4314-9c77-54d7a935ff70"); // WICImagingFactory
        try
        {
            Check(Method<SetSource>(engine, 6)(engine, url));
            Check(Method<Simple>(engine, 32)(engine)); // Play
            int width = 0, height = 0;
            var tick = Method<OnVideoStreamTick>(engine, 44);
            for (var began = DateTime.Now; wanted(); Thread.Sleep(5))
            {
                long time;
                int w, h;
                if (events.Error != null) throw new Exception(events.Error);
                if (tick(engine, out time) != 0 || Method<GetNativeVideoSize>(engine, 40)(engine, out w, out h) != 0 || w == 0 || h == 0)
                {
                    if (width == 0 && DateTime.Now - began > TimeSpan.FromSeconds(20)) throw new Exception("no picture came in 20 s (is miracast.exe allowed through the firewall?)");
                    continue;
                }
                if (w != width || h != height)
                {
                    if (bitmap != IntPtr.Zero) Marshal.Release(bitmap);
                    var format = new Guid("6fddc324-4e03-4bfe-b185-3d77768dc90f"); // GUID_WICPixelFormat32bppBGRA
                    Check(Method<CreateBitmap>(imaging, 17)(imaging, w, h, ref format, 2, out bitmap));
                    width = w;
                    height = h;
                }
                var all = new Rect { Right = w, Bottom = h };
                Check(Method<TransferVideoFrame>(engine, 43)(engine, bitmap, IntPtr.Zero, ref all, IntPtr.Zero));
                var pixels = new byte[w * h * 4];
                Check(Method<CopyPixels>(bitmap, 7)(bitmap, IntPtr.Zero, w * 4, pixels.Length, pixels));
                lock (frame) newest = new Picture { Pixels = pixels, Width = w, Height = h };
                fresh.Set();
            }
        }
        finally
        {
            Method<Simple>(engine, 42)(engine); // Shutdown
            foreach (var p in new[] { bitmap, imaging, engine, factory, options }) if (p != IntPtr.Zero) Marshal.Release(p);
        }
    }

    // Same: nothing differs but the noise of compression, which goes on for ever on a screen where nothing moves.
    static bool Same(byte[] a, byte[] b)
    {
        if (a.Length != b.Length) return false;
        for (int i = 1; i < a.Length; i += 4) // green is most of the brightness
        {
            int d = a[i] - b[i];
            if (d > 8 || d < -8) return false;
        }
        return true;
    }

    static void SaveFrames()
    {
        var kept = new Queue<string>();
        byte[] last = null;
        var quality = new BitmapPropertySet { { "ImageQuality", new BitmapTypedValue(0.9f, PropertyType.Single) } };
        int of = 0;
        for (int n = 1; ; )
        {
            fresh.WaitOne();
            try
            {
                if (of != reading) { of = reading; shape = 0; lying = false; widths.Clear(); } // maybe another device
                Picture p;
                lock (frame) p = newest;
                if (last != null && Same(last, p.Pixels)) continue;
                last = p.Pixels;
                byte[] jpeg;
                var writer = new DataWriter();
                writer.WriteBytes(p.Pixels);
                using (var bitmap = SoftwareBitmap.CreateCopyFromBuffer(writer.DetachBuffer(), BitmapPixelFormat.Bgra8, p.Width, p.Height, BitmapAlphaMode.Ignore))
                using (var stream = new InMemoryRandomAccessStream())
                {
                    var encoder = Wait(BitmapEncoder.CreateAsync(BitmapEncoder.JpegEncoderId, stream, quality));
                    encoder.SetSoftwareBitmap(bitmap);
                    encoder.BitmapTransform.Bounds = Screen(p.Pixels, p.Width, p.Height);
                    Do(encoder.FlushAsync());
                    jpeg = new byte[stream.Size];
                    using (var reader = new DataReader(stream.GetInputStreamAt(0)))
                    {
                        Wait(reader.LoadAsync((uint)jpeg.Length));
                        reader.ReadBytes(jpeg);
                    }
                }
                var name = Path.Combine(dir, "frames", (n++).ToString("D8") + ".jpg");
                File.WriteAllBytes(name + ".part", jpeg);
                File.Move(name + ".part", name);
                kept.Enqueue(name);
                if (kept.Count > 60) File.Delete(kept.Dequeue());
            }
            catch (Exception e) { Log("a frame was not saved: " + e.Message); Thread.Sleep(100); }
        }
    }

    // Screen is where the device's screen is in the picture: always in the middle, with black bars at the sides when it is
    // upright, and above and below when it lies and is longer than 16:9. An app may be black up to its edges too, so the
    // screen's shape is the widest that was seen, in five pictures: one alone may be damaged.
    static double shape;     // its longer side by its shorter; 0: not seen yet
    static readonly Dictionary<int, int> widths = new Dictionary<int, int>(); // of the upright screen: in how many pictures
    static bool lying;

    static BitmapBounds Screen(byte[] pixels, int w, int h)
    {
        Func<int, int, bool> lit = (x, y) => { int i = (y * w + x) * 4; return pixels[i] > 8 || pixels[i + 1] > 8 || pixels[i + 2] > 8; };
        int left = 0, top = 0; // how much is black on both sides
        // A twentieth of a line must be lit: compression smears a few pixels into the bars.
        Func<int, Func<int, bool>, bool> any = (n, at) => { int on = 0; for (int i = 0; i < n; i += 4) if (at(i)) on++; return on > n / 80; };
        while (left < w / 2 && !any(h, y => lit(left, y)) && !any(h, y => lit(w - 1 - left, y))) left++;
        while (top < h / 2 && !any(w, x => lit(x, top)) && !any(w, x => lit(x, h - 1 - top))) top++;
        double across = w - 2 * left, down = h - 2 * top;
        if (across > h) lying = true;
        else if (down > h * 0.86) lying = false; // higher than a phone that lies; else it is too dark to tell
        if (across > 0 && down > 0)
        {
            if (lying && shape == 0 && across > w * 0.98) shape = across / down;
            if (!lying && down > h * 0.86)
            {
                int n, seen = (int)across;
                widths.TryGetValue(seen, out n);
                widths[seen] = n + 1;
                var sure = widths.Where(x => x.Value >= 5).Select(x => x.Key);
                shape = (double)h / (sure.Any() ? sure.Max() : seen);
            }
        }
        double sw = w, sh = h;
        if (shape > 0)
        {
            double k = lying ? shape : 1 / shape; // width by height
            if (k * h < w) sw = k * h; else sh = w / k;
        }
        uint cw = (uint)Math.Min(w, 2 * Math.Ceiling(sw / 2 - 0.01)), ch = (uint)Math.Min(h, 2 * Math.Ceiling(sh / 2 - 0.01));
        return new BitmapBounds { X = ((uint)w - cw) / 2, Y = ((uint)h - ch) / 2, Width = cw, Height = ch };
    }

    // Media Foundation's playback engine and Windows' imaging, called by the position of a method in its interface (from
    // mfmediaengine.h, mfobjects.h and wincodec.h).
    [DllImport("mfplat.dll")]
    static extern int MFStartup(int version, int flags);
    [DllImport("mfplat.dll")]
    static extern int MFCreateAttributes(out IntPtr attributes, int size);
    [DllImport("ole32.dll")]
    static extern int CoCreateInstance(ref Guid cls, IntPtr outer, int context, ref Guid iid, out IntPtr made);

    [ComImport, Guid("fee7c112-e776-42b5-9bbf-0048524e2bd5"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
    public interface IMFMediaEngineNotify { [PreserveSig] int EventNotify(int what, IntPtr p1, int p2); }

    [ComVisible(true)]
    public class Events : IMFMediaEngineNotify
    {
        public volatile string Error;
        public int EventNotify(int what, IntPtr p1, int p2)
        {
            const int error = 5, ended = 19;
            if (what == error) Error = "playback error " + p1 + ", 0x" + p2.ToString("x8");
            if (what == ended) Error = "the end of the video";
            return 0;
        }
    }

    [StructLayout(LayoutKind.Sequential)]
    struct Rect { public int Left, Top, Right, Bottom; }

    delegate int Simple(IntPtr self);
    delegate int SetUInt32(IntPtr self, ref Guid key, int value);
    delegate int SetUnknown(IntPtr self, ref Guid key, [MarshalAs(UnmanagedType.IUnknown)] object value);
    delegate int CreateInstance(IntPtr self, int flags, IntPtr attributes, out IntPtr engine);
    delegate int SetSource(IntPtr self, [MarshalAs(UnmanagedType.BStr)] string url);
    delegate int GetNativeVideoSize(IntPtr self, out int width, out int height);
    delegate int TransferVideoFrame(IntPtr self, IntPtr to, IntPtr part, ref Rect at, IntPtr border);
    delegate int OnVideoStreamTick(IntPtr self, out long time);
    delegate int CreateBitmap(IntPtr self, int width, int height, ref Guid format, int cache, out IntPtr bitmap);
    delegate int CopyPixels(IntPtr self, IntPtr part, int stride, int size, [Out] byte[] pixels);

    static T Method<T>(IntPtr self, int position)
    {
        return (T)(object)Marshal.GetDelegateForFunctionPointer(Marshal.ReadIntPtr(Marshal.ReadIntPtr(self), position * IntPtr.Size), typeof(T));
    }

    static void Check(int result) { Marshal.ThrowExceptionForHR(result); }

    static IntPtr Create(string cls, string iid)
    {
        Guid c = new Guid(cls), i = new Guid(iid);
        IntPtr made;
        Check(CoCreateInstance(ref c, IntPtr.Zero, 1, ref i, out made));
        return made;
    }
}
