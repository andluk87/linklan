namespace LinkLAN.Desktop;

// All window dimensions are in WPF device-independent pixels. Keep deliberate
// resizes from the previous WPF client, including on high-DPI displays.
public static class LayoutPolicy
{
    public const double DefaultWidth = 324;
    public const double DefaultHeight = 434;
    public const double MinimumWidth = 250;
    public const double MinimumHeight = 350;
    public static double RestoreWidth(Preferences preferences) =>
        preferences.WindowLayoutVersion < 1 || preferences.Window.Width < MinimumWidth || preferences.Window.Width > 5000
            ? DefaultWidth : preferences.Window.Width;
    public static double RestoreHeight(Preferences preferences) =>
        preferences.Window.Height < MinimumHeight || preferences.Window.Height > 5000 ? DefaultHeight : preferences.Window.Height;
}
