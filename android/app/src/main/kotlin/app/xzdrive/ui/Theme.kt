package app.xzdrive.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.ui.graphics.Color

// Same neutral palette as the web app (web/src/index.css).
private val Light = lightColorScheme(
    primary = Color(0xFF171717), onPrimary = Color.White,
    primaryContainer = Color(0xFFEBEBEB), onPrimaryContainer = Color(0xFF171717),
    secondaryContainer = Color(0xFFEBEBEB), onSecondaryContainer = Color(0xFF171717),
    background = Color.White, onBackground = Color(0xFF171717),
    surface = Color.White, onSurface = Color(0xFF171717),
    surfaceVariant = Color(0xFFF2F2F2), onSurfaceVariant = Color(0xFF666666),
    surfaceContainer = Color(0xFFFAFAFA), surfaceContainerHigh = Color(0xFFF5F5F5),
    surfaceContainerLow = Color(0xFFFAFAFA), surfaceContainerHighest = Color(0xFFF0F0F0),
    outline = Color(0xFFD4D4D4), outlineVariant = Color(0xFFEBEBEB),
    error = Color(0xFFDA2F35), onError = Color.White,
)

private val Dark = darkColorScheme(
    primary = Color(0xFFEDEDED), onPrimary = Color(0xFF0A0A0A),
    primaryContainer = Color(0xFF232323), onPrimaryContainer = Color(0xFFEDEDED),
    secondaryContainer = Color(0xFF232323), onSecondaryContainer = Color(0xFFEDEDED),
    background = Color(0xFF0A0A0A), onBackground = Color(0xFFEDEDED),
    surface = Color(0xFF0A0A0A), onSurface = Color(0xFFEDEDED),
    surfaceVariant = Color(0xFF1A1A1A), onSurfaceVariant = Color(0xFFA1A1A1),
    surfaceContainer = Color(0xFF111111), surfaceContainerHigh = Color(0xFF161616),
    surfaceContainerLow = Color(0xFF111111), surfaceContainerHighest = Color(0xFF1F1F1F),
    outline = Color(0xFF3A3A3A), outlineVariant = Color(0xFF262626),
    error = Color(0xFFFF6166), onError = Color(0xFF0A0A0A),
)

@Composable
fun XzTheme(content: @Composable () -> Unit) {
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) Dark else Light, content = content)
}

/** The "encrypted" green. */
val encColor: Color
    @Composable @ReadOnlyComposable
    get() = if (isSystemInDarkTheme()) Color(0xFF62C073) else Color(0xFF107D32)
