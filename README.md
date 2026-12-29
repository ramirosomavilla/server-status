# status

Panel retro en la terminal, en amarillo y negro, para un servidor Linux que hostea servicios con Docker. Se abre al iniciar sesión, ya sea por SSH o en la pantalla del equipo. Con `q` volvés a la consola.

```
 ● status   1 Resumen   2 Docker   3 Servicios   4 Archivos       somavilla-server · encendido 29m · 21:28
╭─ cpu ───────────────────────────────── 47°C ─╮╭─ memoria ──────────────────── 3.8 GB ─╮
│ total ■■■■■■■■■■■■■■■■■■■■■■■■■■■■■   9.3%  ││ ram  ■■■■■■■■■■■■■■■■■■■■■■■  18.6%  │
│                                    ⡄         ││ en uso 720 MB · caché 1.5 GB          │
│                                    ⣿⡀ ⡇      ││ swap ■■■■■■■■■■■■■■■■■■■■■■■   0.0%  │
│                                    ⣿⣿⣿⣧      ││                               ⣶⣶⣶⣶    │
│ carga 0.50 0.70 0.72 · 260 procesos          ││                               ⣿⣿⣿⣿    │
╰──────────────────────────────────────────────╯╰───────────────────────────────────────╯
╭─ contenedores 2/2 ──────────────────────── servicios: 25 corriendo · 0 con error ─╮
│  UP  guardia-app-1    ■■■■■■■■■■  0.5%     145 MB  Up 11 minutes (healthy)          │
│  UP  guardia-tunnel-1 ■■■■■■■■■■  0.0%    39.3 MB  Up 28 minutes                    │
╰────────────────────────────────────────────────────────────────────────────────────╯
  1-4  pestañas  Tab  siguiente  ?  ayuda  q  salir
```

## Pestañas

1. **Resumen:** CPU (total y por núcleo), memoria y swap, discos, red, temperatura y carga, con historial en gráficos. También resume los contenedores y los servicios.
2. **Docker:** contenedores con CPU, RAM, puertos y proyecto compose. Abajo se ven en vivo los logs del contenedor elegido. `Enter` muestra los logs completos, `r` reinicia y `s` inicia o detiene.
3. **Servicios:** servicios de systemd con CPU, RAM, tiempo activo, PID, tareas y reinicios. `Enter` abre su journal, `r` y `s` actúan con `sudo` y `a` muestra también los que no están corriendo.
4. **Archivos:** explorador con vista previa. `Enter` abre carpetas y archivos y `←` sube. Además: `e` edita con `$EDITOR` o `nano`, `n` crea una carpeta, `r` renombra, `d` borra, `/` filtra y `.` muestra los ocultos.

Se maneja con el teclado, y también con el mouse en terminales que lo soportan (clic, doble clic y rueda). `?` muestra todas las teclas.

## Liviano

- Es un único binario estático de Go, sin dependencias, de unos 6 MB.
- Mientras está abierto usa unos 10 MB de RAM y ~1 % de CPU.
- Lee `/proc`, los cgroups y el socket de Docker solo mientras está abierto: no corre nada en segundo plano.
- Por SSH usa 256 colores y gráficos braille. En la consola física (`TERM=linux`) cambia a 16 colores y bloques, para la fuente de la consola de Linux. Con `STATUS_BASIC=1` se fuerza ese modo.

## Instalar

Desde la máquina de desarrollo (hace falta Go 1.22 o más nuevo):

```sh
./deploy.sh usuario@servidor
```

El script:
1. compila para la arquitectura del servidor;
2. copia el binario a `/usr/local/bin/status`;
3. agrega a `~/.profile` el bloque que lo abre en cada inicio de sesión interactivo. No afecta a `scp` ni a `ssh host comando`.

Para entrar a la consola sin el panel: `STATUS_SKIP=1`, o simplemente `q`.

Si el usuario no está en el grupo `docker`, la pestaña Docker muestra un aviso. Las acciones sobre servicios necesitan `sudo` sin contraseña.
